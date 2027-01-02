package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/bots"
	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type memReviews struct {
	recs      map[string]*pb.ReviewResponsibility
	decisions map[string][]*pb.ReviewDecision
	history   map[string][]*pb.ReviewModeChange
	calls     int
	fail      error
	sched     map[string]console.ReviewScheduleSpec
}

func (m *memReviews) SaveResponsibility(_ context.Context, rec *pb.ReviewResponsibility) (*pb.ReviewResponsibility, error) {
	m.calls++
	if m.fail != nil {
		return nil, m.fail
	}
	if cur, ok := m.recs[rec.Id]; ok && cur.Revision != rec.Revision || !ok && rec.Revision != 0 {
		return nil, fmt.Errorf("%w: stale", types.ErrConflict)
	}
	saved := proto.Clone(rec).(*pb.ReviewResponsibility)
	saved.Revision++
	m.recs[rec.Id] = saved
	return proto.Clone(saved).(*pb.ReviewResponsibility), nil
}

func (m *memReviews) GetResponsibility(_ context.Context, owner, botID, id string) (*pb.ReviewResponsibility, error) {
	m.calls++
	if m.fail != nil {
		return nil, m.fail
	}
	rec, ok := m.recs[id]
	if !ok || rec.Owner != owner || rec.BotId != botID {
		return nil, bots.ErrNotFound
	}
	return proto.Clone(rec).(*pb.ReviewResponsibility), nil
}

func (m *memReviews) ListResponsibilities(_ context.Context, owner, botID string) iter.Seq2[*pb.ReviewResponsibility, error] {
	m.calls++
	return func(yield func(*pb.ReviewResponsibility, error) bool) {
		for _, r := range m.recs {
			if r.Owner == owner && r.BotId == botID && !yield(proto.Clone(r).(*pb.ReviewResponsibility), nil) {
				return
			}
		}
	}
}

func (m *memReviews) DeleteResponsibility(_ context.Context, owner, botID, id string, revision uint64) error {
	m.calls++
	rec, ok := m.recs[id]
	if !ok || rec.Owner != owner || rec.BotId != botID {
		return bots.ErrNotFound
	}
	if rec.Revision != revision {
		return fmt.Errorf("%w: stale", types.ErrConflict)
	}
	delete(m.recs, id)
	return nil
}

func (m *memReviews) Decisions(_ context.Context, owner, botID, id string) iter.Seq2[*pb.ReviewDecision, error] {
	m.calls++
	return func(yield func(*pb.ReviewDecision, error) bool) {
		if rec, ok := m.recs[id]; !ok || rec.Owner != owner || rec.BotId != botID {
			yield(nil, bots.ErrNotFound)
			return
		}
		for _, d := range m.decisions[id] {
			if !yield(proto.Clone(d).(*pb.ReviewDecision), nil) {
				return
			}
		}
	}
}

func (m *memReviews) ModeHistory(_ context.Context, owner, botID, id string) iter.Seq2[*pb.ReviewModeChange, error] {
	m.calls++
	return func(yield func(*pb.ReviewModeChange, error) bool) {
		if rec, ok := m.recs[id]; !ok || rec.Owner != owner || rec.BotId != botID {
			yield(nil, bots.ErrNotFound)
			return
		}
		for _, c := range m.history[id] {
			if !yield(proto.Clone(c).(*pb.ReviewModeChange), nil) {
				return
			}
		}
	}
}

func (m *memReviews) CheckSchedule(console.ReviewScheduleSpec) error { return nil }

func (m *memReviews) ReconcileSchedule(_ context.Context, rec *pb.ReviewResponsibility, spec console.ReviewScheduleSpec) error {
	if m.sched == nil {
		m.sched = map[string]console.ReviewScheduleSpec{}
	}
	m.sched[rec.Id] = spec
	return nil
}

func (m *memReviews) RemoveSchedule(_ context.Context, _, _, id string) error {
	delete(m.sched, id)
	return nil
}

func (m *memReviews) ReviewSchedule(_ context.Context, _, _, id string) (console.ReviewScheduleView, error) {
	spec, ok := m.sched[id]
	if !ok {
		return console.ReviewScheduleView{State: "missing"}, nil
	}
	return console.ReviewScheduleView{State: "scheduled", Cadence: spec.Cadence, RulesPaths: spec.Rules}, nil
}

type reviewSkillSet map[string]string

func (s reviewSkillSet) ProfileVersion(name string) (string, bool, error) {
	v, ok := s[name]
	return v, ok, nil
}

type unavailableReviewSkills struct{}

func (unavailableReviewSkills) ProfileVersion(string) (string, bool, error) {
	return "", false, fmt.Errorf("%w: refresh profile skills", console.ErrUnavailable)
}

func TestReviewRoutesReturnUnavailableWhenProfileRefreshFails(t *testing.T) {
	t.Parallel()
	rig := newReviewRig(t)
	rig.srv.cfg.ReviewSkills = unavailableReviewSkills{}
	w := rig.do(http.MethodPost, reviewBase, rig.alice, `{"repositories":["acme/widgets"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"]}`)
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "not installed") {
		t.Fatalf("failed refresh: %d %s", w.Code, w.Body)
	}
	if len(rig.store.recs) != 0 {
		t.Fatal("a failed refresh stored a responsibility")
	}
}

type reviewRig struct {
	srv   *Server
	store *memReviews
	alice string
	bob   string
}

func newReviewRig(t *testing.T) *reviewRig {
	t.Helper()
	store := &memReviews{recs: map[string]*pb.ReviewResponsibility{}}
	users := append(enrolledAlice(), config.UserConfig{ID: "bob", Channels: []config.UserChannelAddrConfig{{Type: ChannelREST, Address: "bob@idp"}}})
	srv := NewServer(RESTConfig{
		JWTValidator: webAuthValidator(t), Users: users, RequireAuth: true,
		Bots:         stubBots{rec: &pb.BotRecord{Id: "worker", Owner: "user:alice", Revision: 1}},
		Reviews:      store,
		ReviewSkills: reviewSkillSet{"pr-review": "1.2.0"},
	}, &captureRunner{})
	rig := &reviewRig{srv: srv, store: store, alice: mintJWTWith(t, "alice@idp", nil), bob: mintJWTWith(t, "bob@idp", nil)}
	for _, user := range []string{"alice", "bob"} {
		if err := srv.logins.put(&loginSession{ID: user, UserID: user, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	return rig
}

func (r *reviewRig) do(method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.srv.handleBots(w, req)
	return w
}

func decodeReview(t *testing.T, w *httptest.ResponseRecorder) console.ReviewResponsibilityView {
	t.Helper()
	var v console.ReviewResponsibilityView
	if err := json.NewDecoder(io.LimitReader(w.Body, 1<<20)).Decode(&v); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	return v
}

const reviewBase = "/v1/bots/worker/review-responsibilities"

func TestReviewRoutesRefuseNonOwnersAndAnonymous(t *testing.T) {
	t.Parallel()
	rig := newReviewRig(t)
	created := decodeReview(t, rig.do(http.MethodPost, reviewBase, rig.alice, `{"repositories":["acme/widgets"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"]}`))
	item := fmt.Sprintf("%s/%s", reviewBase, created.ID)
	calls := rig.store.calls
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, reviewBase, ""},
		{http.MethodPost, reviewBase, `{"repositories":["acme/widgets"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"]}`},
		{http.MethodGet, item, ""},
		{http.MethodPatch, item, `{"revision":1,"quiet_period":"1m"}`},
		{http.MethodDelete, item + "?revision=1", ""},
		{http.MethodPost, item + "/mode", `{"mode":"active","reason":"go","revision":1}`},
		{http.MethodGet, item + "/decisions", ""},
		{http.MethodGet, item + "/mode-history", ""},
	} {
		if w := rig.do(tc.method, tc.path, rig.bob, tc.body); w.Code != http.StatusForbidden {
			t.Errorf("non-owner %s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
		if w := rig.do(tc.method, tc.path, "", tc.body); w.Code != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
	if rig.store.calls != calls || rig.store.recs[created.ID].Revision != created.Revision {
		t.Fatal("a refused caller reached the store")
	}
}

func (r *reviewRig) expect(t *testing.T, label string, want int, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := r.do(method, path, token, body)
	if w.Code != want {
		t.Fatalf("%s: %d want %d: %s", label, w.Code, want, w.Body)
	}
	return w
}

func TestReviewCreateIgnoresClientIdentityAndModeOverREST(t *testing.T) {
	t.Parallel()
	rig := newReviewRig(t)
	w := rig.expect(t, "create", http.StatusCreated, http.MethodPost, reviewBase, rig.alice, `{"id":"chosen","owner":"user:bob","bot_id":"elsewhere","mode":"active","revision":9,"mode_changed_by":"user:bob","repositories":["Acme/Widgets"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"]}`)
	created := decodeReview(t, w)
	stored := rig.store.recs[created.ID]
	if created.ID == "chosen" || stored.Owner != "user:alice" || stored.BotId != "worker" || stored.Mode != pb.ReviewMode_REVIEW_MODE_SHADOW || stored.ModeChangedBy != "" || created.Revision != 1 {
		t.Fatalf("client-supplied identity or mode was honoured: %+v", stored)
	}
	if _, ok := rig.store.recs["chosen"]; ok {
		t.Fatal("client-chosen id was stored")
	}
	w = rig.expect(t, "patch", http.StatusOK, http.MethodPatch, reviewBase+"/"+created.ID, rig.alice, `{"revision":1,"quiet_period":"1m","mode":"active","owner":"user:bob"}`)
	if patched := decodeReview(t, w); patched.Mode != "shadow" || rig.store.recs[created.ID].Owner != "user:alice" {
		t.Fatalf("patch moved mode or owner: %+v", patched)
	}
}

func TestReviewOwnAuthorRepositoriesOverREST(t *testing.T) {
	t.Parallel()
	rig := newReviewRig(t)
	created := decodeReview(t, rig.expect(t, "create", http.StatusCreated, http.MethodPost, reviewBase, rig.alice,
		`{"repositories":["Acme/Widgets","acme/gears"],"own_author_repositories":[" Acme/Widgets ","ACME/GEARS","acme/widgets"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"]}`))
	if want := []string{"acme/gears", "acme/widgets"}; !slices.Equal(created.OwnAuthorRepositories, want) {
		t.Fatalf("create returned %v, want %v", created.OwnAuthorRepositories, want)
	}
	item := reviewBase + "/" + created.ID
	rig.expect(t, "remove a repository with own-author reviews enabled", http.StatusBadRequest, http.MethodPatch, item, rig.alice,
		`{"revision":1,"repositories":["acme/widgets"]}`)
	rig.expect(t, "enable own-author reviews outside repositories", http.StatusBadRequest, http.MethodPatch, item, rig.alice,
		`{"revision":1,"own_author_repositories":["acme/other"]}`)
	patched := decodeReview(t, rig.expect(t, "patch both lists", http.StatusOK, http.MethodPatch, item, rig.alice,
		`{"revision":1,"repositories":["ACME/WIDGETS"],"own_author_repositories":[" Acme/Widgets ","acme/widgets"]}`))
	want := []string{"acme/widgets"}
	if !slices.Equal(patched.OwnAuthorRepositories, want) || patched.Revision != 2 || patched.Mode != created.Mode {
		t.Fatalf("patch returned %+v", patched)
	}
	if got := decodeReview(t, rig.expect(t, "read back", http.StatusOK, http.MethodGet, item, rig.alice, "")); !slices.Equal(got.OwnAuthorRepositories, want) {
		t.Fatalf("get returned %v, want %v", got.OwnAuthorRepositories, want)
	}
	cleared := decodeReview(t, rig.expect(t, "clear", http.StatusOK, http.MethodPatch, item, rig.alice,
		`{"revision":2,"own_author_repositories":[]}`))
	if cleared.OwnAuthorRepositories == nil || len(cleared.OwnAuthorRepositories) != 0 {
		t.Fatalf("clear returned %#v, want an empty array", cleared.OwnAuthorRepositories)
	}
}

func TestReviewReadsAndRevisionChecksOverREST(t *testing.T) {
	t.Parallel()
	rig := newReviewRig(t)
	created := decodeReview(t, rig.expect(t, "create", http.StatusCreated, http.MethodPost, reviewBase, rig.alice, `{"repositories":["acme/widgets"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"]}`))
	item := reviewBase + "/" + created.ID
	if w := rig.expect(t, "list", http.StatusOK, http.MethodGet, reviewBase, rig.alice, ""); !strings.Contains(w.Body.String(), created.ID) || !strings.Contains(w.Body.String(), `"responsibilities"`) {
		t.Fatalf("list body %s", w.Body)
	}
	if got := decodeReview(t, rig.expect(t, "get", http.StatusOK, http.MethodGet, item, rig.alice, "")); got.ID != created.ID {
		t.Fatalf("get returned %+v", got)
	}
	rig.expect(t, "stale patch", http.StatusConflict, http.MethodPatch, item, rig.alice, `{"revision":7,"quiet_period":"1m"}`)
	rig.expect(t, "patch without revision", http.StatusConflict, http.MethodPatch, item, rig.alice, `{"quiet_period":"1m"}`)
	rig.expect(t, "stale mode", http.StatusConflict, http.MethodPost, item+"/mode", rig.alice, `{"mode":"active","reason":"matched","revision":7}`)
	rig.expect(t, "mode without a reason", http.StatusBadRequest, http.MethodPost, item+"/mode", rig.alice, `{"mode":"active","revision":1}`)
	rig.expect(t, "delete without revision", http.StatusBadRequest, http.MethodDelete, item, rig.alice, "")
	rig.expect(t, "stale delete", http.StatusConflict, http.MethodDelete, item+"?revision=7", rig.alice, "")
	if rig.store.recs[created.ID].Revision != 1 {
		t.Fatal("a refused request changed the record")
	}
}

func TestReviewCutoverRollbackAndDeleteOverREST(t *testing.T) {
	t.Parallel()
	rig := newReviewRig(t)
	created := decodeReview(t, rig.expect(t, "create", http.StatusCreated, http.MethodPost, reviewBase, rig.alice, `{"repositories":["acme/widgets"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"],"quiet_period":"2m"}`))
	item := reviewBase + "/" + created.ID
	active := decodeReview(t, rig.expect(t, "cutover", http.StatusOK, http.MethodPost, item+"/mode", rig.alice, `{"mode":"active","reason":"matched legacy","revision":1}`))
	if active.Mode != "active" || active.ModeChangedBy != "user:alice" || active.ModeReason != "matched legacy" || active.ModeChangedAt == "" || active.QuietPeriod != "2m0s" || active.Revision != 2 {
		t.Fatalf("cutover view %+v", active)
	}
	if got := decodeReview(t, rig.expect(t, "readback after cutover", http.StatusOK, http.MethodGet, item, rig.alice, "")); got.Mode != "active" || got.ModeReason != "matched legacy" || got.Revision != 2 {
		t.Fatalf("readback after cutover %+v", got)
	}
	back := decodeReview(t, rig.expect(t, "rollback", http.StatusOK, http.MethodPost, item+"/mode", rig.alice, `{"mode":"shadow","reason":"too noisy","revision":2}`))
	if back.Mode != "shadow" || back.ModeReason != "too noisy" || back.Revision != 3 {
		t.Fatalf("rollback view %+v", back)
	}
	if got := decodeReview(t, rig.expect(t, "readback after rollback", http.StatusOK, http.MethodGet, item, rig.alice, "")); got.Mode != "shadow" || got.ModeReason != "too noisy" || got.Revision != 3 {
		t.Fatalf("readback after rollback %+v", got)
	}
	rig.expect(t, "delete", http.StatusNoContent, http.MethodDelete, item+"?revision=3", rig.alice, "")
	rig.expect(t, "get after delete", http.StatusNotFound, http.MethodGet, item, rig.alice, "")
}

func TestReviewRoutesRejectInvalidBodiesAndShapes(t *testing.T) {
	t.Parallel()
	rig := newReviewRig(t)
	for name, tc := range map[string]struct {
		method, path, body string
		want               int
	}{
		"unknown skill":      {http.MethodPost, reviewBase, `{"repositories":["acme/widgets"],"profile_skill":"nope"}`, http.StatusBadRequest},
		"wildcard repo":      {http.MethodPost, reviewBase, `{"repositories":["acme/*"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"]}`, http.StatusBadRequest},
		"malformed repo":     {http.MethodPost, reviewBase, `{"repositories":["acme"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"]}`, http.StatusBadRequest},
		"malformed json":     {http.MethodPost, reviewBase, `{`, http.StatusBadRequest},
		"collection method":  {http.MethodPut, reviewBase, ``, http.StatusMethodNotAllowed},
		"item method":        {http.MethodPut, reviewBase + "/rr-x", ``, http.StatusMethodNotAllowed},
		"mode method":        {http.MethodGet, reviewBase + "/rr-x/mode", ``, http.StatusMethodNotAllowed},
		"unknown subroute":   {http.MethodGet, reviewBase + "/rr-x/other", ``, http.StatusNotFound},
		"decisions post":     {http.MethodPost, reviewBase + "/rr-x/decisions", `{}`, http.StatusMethodNotAllowed},
		"decisions delete":   {http.MethodDelete, reviewBase + "/rr-x/decisions", ``, http.StatusMethodNotAllowed},
		"decisions missing":  {http.MethodGet, reviewBase + "/rr-missing/decisions", ``, http.StatusNotFound},
		"decisions too deep": {http.MethodGet, reviewBase + "/rr-x/decisions/more", ``, http.StatusNotFound},
		"history post":       {http.MethodPost, reviewBase + "/rr-x/mode-history", `{}`, http.StatusMethodNotAllowed},
		"history delete":     {http.MethodDelete, reviewBase + "/rr-x/mode-history", ``, http.StatusMethodNotAllowed},
		"history missing":    {http.MethodGet, reviewBase + "/rr-missing/mode-history", ``, http.StatusNotFound},
		"history too deep":   {http.MethodGet, reviewBase + "/rr-x/mode-history/more", ``, http.StatusNotFound},
		"too deep":           {http.MethodGet, reviewBase + "/rr-x/mode/extra", ``, http.StatusNotFound},
		"missing record":     {http.MethodGet, reviewBase + "/rr-missing", ``, http.StatusNotFound},
		"empty id":           {http.MethodGet, reviewBase + "//mode", ``, http.StatusNotFound},
		"non numeric rev":    {http.MethodDelete, reviewBase + "/rr-x?revision=abc", ``, http.StatusBadRequest},
		"negative revision":  {http.MethodDelete, reviewBase + "/rr-x?revision=-1", ``, http.StatusBadRequest},
		"mode on missing id": {http.MethodPost, reviewBase + "/rr-missing/mode", `{"mode":"active","reason":"x","revision":1}`, http.StatusNotFound},
	} {
		if w := rig.do(tc.method, tc.path, rig.alice, tc.body); w.Code != tc.want {
			t.Errorf("%s: %d want %d: %s", name, w.Code, tc.want, w.Body)
		}
	}
	if len(rig.store.recs) != 0 {
		t.Fatal("an invalid request stored a record")
	}
}

func TestReviewRoutesMapStoreFailuresToDefiniteStatuses(t *testing.T) {
	t.Parallel()
	rig := newReviewRig(t)
	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"rejected by the leader": {fmt.Errorf("%w: review responsibility limit reached", console.ErrInvalid), http.StatusBadRequest},
		"no leader":              {fmt.Errorf("%w: no leader", console.ErrUnavailable), http.StatusServiceUnavailable},
		"conflict":               {fmt.Errorf("%w: stale", types.ErrConflict), http.StatusConflict},
		"unclassified fault":     {errors.New("disk exploded"), http.StatusInternalServerError},
	} {
		rig.store.fail = tc.err
		if w := rig.do(http.MethodPost, reviewBase, rig.alice, `{"repositories":["acme/widgets"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"]}`); w.Code != tc.want {
			t.Errorf("%s: %d want %d: %s", name, w.Code, tc.want, w.Body)
		}
	}
}

func TestReviewRoutesUnavailableWithoutState(t *testing.T) {
	t.Parallel()
	rig := newReviewRig(t)
	rig.srv.cfg.Reviews = nil
	if w := rig.do(http.MethodGet, reviewBase, rig.alice, ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestReviewRoutesEnforceCookieCSRF(t *testing.T) {
	t.Parallel()
	rig := newReviewRig(t)
	do := func(method, origin, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://console"+reviewBase, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: LoginCookieName, Value: "alice"})
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		rig.srv.handleBots(w, r)
		return w
	}
	const body = `{"repositories":["acme/widgets"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"]}`
	for _, origin := range []string{"", "http://elsewhere"} {
		if w := do(http.MethodPost, origin, body); w.Code != http.StatusForbidden || len(rig.store.recs) != 0 {
			t.Fatalf("cross-site create %q: %d %s", origin, w.Code, w.Body)
		}
	}
	if w := do(http.MethodPost, "http://console", body); w.Code != http.StatusCreated {
		t.Fatalf("same-origin create: %d %s", w.Code, w.Body)
	}
	if w := do(http.MethodGet, "", ""); w.Code != http.StatusOK {
		t.Fatalf("cookie read: %d %s", w.Code, w.Body)
	}
}

func TestReviewRoutesCarryTheScheduleFieldsAndFollowTheResponsibility(t *testing.T) {
	t.Parallel()
	rig := newReviewRig(t)
	rig.expect(t, "create without rules", http.StatusBadRequest, http.MethodPost, reviewBase, rig.alice, `{"repositories":["acme/widgets"],"profile_skill":"pr-review"}`)
	created := decodeReview(t, rig.expect(t, "create", http.StatusCreated, http.MethodPost, reviewBase, rig.alice, `{"repositories":["acme/widgets"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"],"schedule":"@every 30m"}`))
	item := reviewBase + "/" + created.ID
	if spec := rig.store.sched[created.ID]; spec.Cadence != "@every 30m" || len(spec.Rules) != 1 {
		t.Fatalf("create did not reach the schedule: %+v", spec)
	}
	rig.expect(t, "patch", http.StatusOK, http.MethodPatch, item, rig.alice, `{"revision":1,"schedule":"@every 1h","rules_paths":["docs/a.md","docs/b.md"]}`)
	if spec := rig.store.sched[created.ID]; spec.Cadence != "@every 1h" || len(spec.Rules) != 2 {
		t.Fatalf("patch did not reach the schedule: %+v", spec)
	}
	if w := rig.expect(t, "get", http.StatusOK, http.MethodGet, item, rig.alice, ""); !strings.Contains(w.Body.String(), `"schedule":{"state":"scheduled"`) {
		t.Fatalf("view omits the schedule: %s", w.Body)
	}
	rig.expect(t, "delete", http.StatusNoContent, http.MethodDelete, item+"?revision=2", rig.alice, "")
	if _, ok := rig.store.sched[created.ID]; ok {
		t.Fatal("delete left the schedule")
	}
}

func TestReviewDecisionsOverRESTAreOwnerScopedOrderedAndReadOnly(t *testing.T) {
	t.Parallel()
	rig := newReviewRig(t)
	created := decodeReview(t, rig.expect(t, "create", http.StatusCreated, http.MethodPost, reviewBase, rig.alice, `{"repositories":["acme/widgets"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"]}`))
	at := func(min int) *timestamppb.Timestamp {
		return timestamppb.New(time.Date(2026, 12, 16, 10, min, 0, 0, time.UTC))
	}
	head := strings.Repeat("a", 40)
	rig.store.decisions = map[string][]*pb.ReviewDecision{created.ID: {
		{ResponsibilityId: created.ID, Repository: "acme/widgets", PrNumber: 2, HeadSha: head, BaseSha: head, Holds: []string{"draft"}, EvaluatedAt: at(1), ResponsibilityRevision: 1, ProfileSkill: "pr-review", ProfileVersion: "1.2.0", Mode: pb.ReviewMode_REVIEW_MODE_SHADOW},
		{ResponsibilityId: created.ID, Repository: "acme/widgets", PrNumber: 1, HeadSha: head, BaseSha: head, Eligible: true, EvaluatedAt: at(5), ResponsibilityRevision: 1, ProfileSkill: "pr-review", ProfileVersion: "1.2.0", Mode: pb.ReviewMode_REVIEW_MODE_SHADOW},
	}}
	path := reviewBase + "/" + created.ID + "/decisions"
	w := rig.expect(t, "decisions", http.StatusOK, http.MethodGet, path, rig.alice, "")
	var got struct {
		Bot, Responsibility string
		Decisions           []console.ReviewDecisionView
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Bot != "worker" || got.Responsibility != created.ID || len(got.Decisions) != 2 {
		t.Fatalf("body %s", w.Body)
	}
	if first, second := got.Decisions[0], got.Decisions[1]; first.PR != 1 || !first.Eligible || first.EvaluatedAt != "2026-12-16T10:05:00Z" || first.Mode != "shadow" || first.ProfileVersion != "1.2.0" || first.ResponsibilityRevision != 1 || second.PR != 2 || second.Holds[0] != "draft" {
		t.Fatalf("decisions not newest first or lost fields: %+v", got.Decisions)
	}
	again := rig.expect(t, "decisions again", http.StatusOK, http.MethodGet, path, rig.alice, "")
	if again.Body.String() != w.Body.String() {
		t.Fatal("the same log rendered differently")
	}
	before := len(rig.store.decisions[created.ID])
	rig.expect(t, "post", http.StatusMethodNotAllowed, http.MethodPost, path, rig.alice, `{}`)
	if len(rig.store.decisions[created.ID]) != before {
		t.Fatal("the route wrote")
	}
}

func TestReviewModeHistoryOverRESTIsOwnerScopedOrderedAndReadOnly(t *testing.T) {
	t.Parallel()
	rig := newReviewRig(t)
	created := decodeReview(t, rig.expect(t, "create", http.StatusCreated, http.MethodPost, reviewBase, rig.alice, `{"repositories":["acme/widgets"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"]}`))
	at := func(min int) *timestamppb.Timestamp {
		return timestamppb.New(time.Date(2026, 12, 16, 10, min, 0, 0, time.UTC))
	}
	rig.store.history = map[string][]*pb.ReviewModeChange{created.ID: {
		{ResponsibilityId: created.ID, From: pb.ReviewMode_REVIEW_MODE_SHADOW, To: pb.ReviewMode_REVIEW_MODE_ACTIVE, Actor: "user:alice", Reason: "cutover", At: at(1), Revision: 2, Sequence: 1},
		{ResponsibilityId: created.ID, From: pb.ReviewMode_REVIEW_MODE_ACTIVE, To: pb.ReviewMode_REVIEW_MODE_SHADOW, Actor: "user:alice", Reason: "rollback", At: at(5), Revision: 3, Sequence: 2},
	}}
	path := reviewBase + "/" + created.ID + "/mode-history"
	w := rig.expect(t, "history", http.StatusOK, http.MethodGet, path, rig.alice, "")
	var got struct {
		Bot, Responsibility string
		History             []console.ReviewModeHistoryView
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Bot != "worker" || got.Responsibility != created.ID || len(got.History) != 2 {
		t.Fatalf("body %s", w.Body)
	}
	if first, second := got.History[0], got.History[1]; first.Sequence != 2 || first.From != "active" || first.To != "shadow" || first.Reason != "rollback" || first.At != "2026-12-16T10:05:00Z" || second.Sequence != 1 || second.To != "active" {
		t.Fatalf("history not newest first or lost fields: %+v", got.History)
	}
	if again := rig.expect(t, "history again", http.StatusOK, http.MethodGet, path, rig.alice, ""); again.Body.String() != w.Body.String() {
		t.Fatal("the same history rendered differently")
	}
	rig.expect(t, "post", http.StatusMethodNotAllowed, http.MethodPost, path, rig.alice, `{}`)
	rig.expect(t, "other owner", http.StatusForbidden, http.MethodGet, path, rig.bob, "")
}
