package console

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/bots"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const reviewTestOwnerLimit = 3

var reviewTestNow = time.Date(2026, 12, 17, 10, 30, 0, 0, time.UTC)

type fakeSchedule struct {
	owner, bot, cadence string
	rules               []string
	enabled             bool
}

type fakeReviews struct {
	recs      map[string]*pb.ReviewResponsibility
	decisions map[string][]*pb.ReviewDecision
	history   map[string][]*pb.ReviewModeChange
	calls     int
	// sched is keyed by responsibility ID, like the real store's derived schedule identity.
	sched                     map[string]*fakeSchedule
	schedCalls                int
	failReconcile, failRemove error
	checked                   []ReviewScheduleSpec
}

func (f *fakeReviews) CheckSchedule(spec ReviewScheduleSpec) error {
	f.checked = append(f.checked, spec)
	if spec.Cadence == "bad" {
		return fmt.Errorf("%w: cadence", ErrInvalid)
	}
	if spec.Rules != nil && (len(spec.Rules) == 0 || slices.Contains(spec.Rules, "../x")) {
		return fmt.Errorf("%w: rules", ErrInvalid)
	}
	return nil
}

func (f *fakeReviews) ReconcileSchedule(_ context.Context, rec *pb.ReviewResponsibility, spec ReviewScheduleSpec) error {
	f.schedCalls++
	if f.failReconcile != nil {
		return f.failReconcile
	}
	cur := f.sched[rec.Id]
	if cur != nil && (cur.owner != rec.Owner || cur.bot != rec.BotId) {
		return ErrForbidden
	}
	if cur == nil {
		if spec.Cadence == "" || spec.Rules == nil {
			return fmt.Errorf("%w: restore needs cadence and rules", ErrInvalid)
		}
		cur = &fakeSchedule{owner: rec.Owner, bot: rec.BotId}
		f.sched[rec.Id] = cur
	}
	cur.cadence = cmp.Or(spec.Cadence, cur.cadence)
	if spec.Rules != nil {
		cur.rules = slices.Clone(spec.Rules)
	}
	cur.enabled = rec.Mode == pb.ReviewMode_REVIEW_MODE_SHADOW
	return nil
}

func (f *fakeReviews) RemoveSchedule(_ context.Context, owner, bot, id string) error {
	f.schedCalls++
	if f.failRemove != nil {
		return f.failRemove
	}
	if cur := f.sched[id]; cur != nil {
		if cur.owner != owner || cur.bot != bot {
			return ErrForbidden
		}
		delete(f.sched, id)
	}
	return nil
}

func (f *fakeReviews) ReviewSchedule(_ context.Context, owner, bot, id string) (ReviewScheduleView, error) {
	cur := f.sched[id]
	switch {
	case cur == nil:
		return ReviewScheduleView{State: "missing"}, nil
	case cur.owner != owner || cur.bot != bot:
		return ReviewScheduleView{}, ErrForbidden
	case !cur.enabled:
		return ReviewScheduleView{State: "paused", Cadence: cur.cadence, RulesPaths: cur.rules}, nil
	}
	return ReviewScheduleView{State: "scheduled", Cadence: cur.cadence, RulesPaths: cur.rules}, nil
}

func (f *fakeReviews) SaveResponsibility(_ context.Context, rec *pb.ReviewResponsibility) (*pb.ReviewResponsibility, error) {
	f.calls++
	cur, ok := f.recs[rec.Id]
	switch {
	case !ok && rec.Revision != 0, ok && cur.Revision != rec.Revision:
		return nil, fmt.Errorf("%w: stale", types.ErrConflict)
	case !ok && f.liveFor(rec.Owner) >= reviewTestOwnerLimit:
		return nil, fmt.Errorf("%w: limit reached", ErrInvalid)
	}
	saved := proto.Clone(rec).(*pb.ReviewResponsibility)
	saved.Revision++
	f.recs[rec.Id] = saved
	return proto.Clone(saved).(*pb.ReviewResponsibility), nil
}

func (f *fakeReviews) Decisions(_ context.Context, owner, botID, id string) iter.Seq2[*pb.ReviewDecision, error] {
	f.calls++
	return func(yield func(*pb.ReviewDecision, error) bool) {
		if rec, ok := f.recs[id]; !ok || rec.Owner != owner || rec.BotId != botID {
			yield(nil, bots.ErrNotFound)
			return
		}
		for _, d := range f.decisions[id] {
			if !yield(proto.Clone(d).(*pb.ReviewDecision), nil) {
				return
			}
		}
	}
}

func (f *fakeReviews) ModeHistory(_ context.Context, owner, botID, id string) iter.Seq2[*pb.ReviewModeChange, error] {
	f.calls++
	return func(yield func(*pb.ReviewModeChange, error) bool) {
		if rec, ok := f.recs[id]; !ok || rec.Owner != owner || rec.BotId != botID {
			yield(nil, bots.ErrNotFound)
			return
		}
		for _, c := range f.history[id] {
			if !yield(proto.Clone(c).(*pb.ReviewModeChange), nil) {
				return
			}
		}
	}
}

func (f *fakeReviews) liveFor(owner string) (n int) {
	for _, r := range f.recs {
		if r.Owner == owner {
			n++
		}
	}
	return n
}

func (f *fakeReviews) GetResponsibility(_ context.Context, owner, botID, id string) (*pb.ReviewResponsibility, error) {
	f.calls++
	rec, ok := f.recs[id]
	if !ok || rec.Owner != owner || rec.BotId != botID {
		return nil, bots.ErrNotFound
	}
	return proto.Clone(rec).(*pb.ReviewResponsibility), nil
}

func (f *fakeReviews) ListResponsibilities(_ context.Context, owner, botID string) iter.Seq2[*pb.ReviewResponsibility, error] {
	f.calls++
	return func(yield func(*pb.ReviewResponsibility, error) bool) {
		for _, id := range slices.Sorted(func(y func(string) bool) {
			for id := range f.recs {
				if !y(id) {
					return
				}
			}
		}) {
			if r := f.recs[id]; r.Owner == owner && r.BotId == botID && !yield(proto.Clone(r).(*pb.ReviewResponsibility), nil) {
				return
			}
		}
	}
}

func (f *fakeReviews) DeleteResponsibility(_ context.Context, owner, botID, id string, revision uint64) error {
	f.calls++
	rec, ok := f.recs[id]
	if !ok || rec.Owner != owner || rec.BotId != botID {
		return bots.ErrNotFound
	}
	if rec.Revision != revision {
		return fmt.Errorf("%w: stale", types.ErrConflict)
	}
	delete(f.recs, id)
	return nil
}

type fakeSkills map[string]string

func (f fakeSkills) ProfileVersion(name string) (string, bool, error) {
	v, ok := f[name]
	return v, ok, nil
}

type reviewHarness struct {
	svc    *Service
	store  *fakeReviews
	alice  *types.Claims
	bob    *types.Claims
	skills fakeSkills
}

func newReviewHarness(t *testing.T) *reviewHarness {
	t.Helper()
	h := &reviewHarness{store: &fakeReviews{recs: map[string]*pb.ReviewResponsibility{}, sched: map[string]*fakeSchedule{}}, alice: &types.Claims{UserID: "alice"}, bob: &types.Claims{UserID: "bob"}, skills: fakeSkills{"pr-review": "1.2.0", "other-review": "0.4.0"}}
	botStore := &testBots{rec: &pb.BotRecord{Id: "worker", Owner: "user:alice", Revision: 3}}
	h.svc = New(Config{Bots: botStore, Reviews: h.store, ReviewSkills: h.skills, Now: func() time.Time { return reviewTestNow }})
	return h
}

func validInput() ReviewResponsibilityInput {
	return ReviewResponsibilityInput{Repositories: []string{"Acme/Widgets", "acme/gears"}, ProfileSkill: "pr-review", RulesPaths: []string{"docs/rules.md"}}
}

func (h *reviewHarness) create(t *testing.T) ReviewResponsibilityView {
	t.Helper()
	v, err := h.svc.CreateReviewResponsibility(t.Context(), h.alice, "worker", validInput())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestReviewResponsibilitiesRefuseNonOwnersOnEveryOperation(t *testing.T) {
	h := newReviewHarness(t)
	existing := h.create(t)
	before, beforeSched := h.store.calls, h.store.schedCalls
	rev := existing.Revision
	ctx := t.Context()
	ops := map[string]func(*types.Claims) error{
		"list": func(c *types.Claims) error { _, err := h.svc.ReviewResponsibilities(ctx, c, "worker"); return err },
		"get": func(c *types.Claims) error {
			_, err := h.svc.ReviewResponsibility(ctx, c, "worker", existing.ID)
			return err
		},
		"create": func(c *types.Claims) error {
			_, err := h.svc.CreateReviewResponsibility(ctx, c, "worker", validInput())
			return err
		},
		"update": func(c *types.Claims) error {
			_, err := h.svc.UpdateReviewResponsibility(ctx, c, "worker", existing.ID, ReviewResponsibilityPatch{Revision: &rev})
			return err
		},
		"delete": func(c *types.Claims) error {
			return h.svc.DeleteReviewResponsibility(ctx, c, "worker", existing.ID, &rev)
		},
		"decisions": func(c *types.Claims) error {
			_, err := h.svc.ReviewDecisions(ctx, c, "worker", existing.ID)
			return err
		},
		"mode": func(c *types.Claims) error {
			_, err := h.svc.SetReviewMode(ctx, c, "worker", existing.ID, ReviewModeChange{Mode: "active", Reason: "go", Revision: &rev})
			return err
		},
	}
	for name, op := range ops {
		for _, claims := range []*types.Claims{h.bob, nil, {UserID: " "}} {
			if err := op(claims); !errors.Is(err, ErrForbidden) && !errors.Is(err, ErrUnauthenticated) {
				t.Errorf("%s as %+v: %v", name, claims, err)
			}
		}
	}
	if h.store.calls != before || h.store.schedCalls != beforeSched || len(h.store.checked) != 1 {
		t.Fatalf("a refused caller reached the store %d times and the schedules %d times", h.store.calls-before, h.store.schedCalls-beforeSched)
	}
}

func TestReviewResponsibilityCreateIsShadowServerOwnedAndPinned(t *testing.T) {
	h := newReviewHarness(t)
	first, second := h.create(t), h.create(t)
	if first.ID == second.ID || !strings.HasPrefix(first.ID, reviewIDPrefix) {
		t.Fatalf("ids %q %q", first.ID, second.ID)
	}
	stored := h.store.recs[first.ID]
	if stored.Owner != "user:alice" || stored.BotId != "worker" {
		t.Fatalf("owner %q bot %q", stored.Owner, stored.BotId)
	}
	if stored.Mode != pb.ReviewMode_REVIEW_MODE_SHADOW || stored.ModeChangedBy != "" || stored.ModeChangedAt != nil || stored.ModeReason != "" {
		t.Fatalf("new responsibility is not a clean SHADOW record: %v", stored)
	}
	if first.Mode != "shadow" || first.ProfileVersion != "1.2.0" || first.StackPolicy != "base_merged" {
		t.Fatalf("view %+v", first)
	}
	if want := []string{"acme/gears", "acme/widgets"}; !slices.Equal(first.Repositories, want) {
		t.Fatalf("repositories %v", first.Repositories)
	}
	if first.QuietPeriod != DefaultReviewQuietPeriod.String() || first.FollowUpTimeout != DefaultReviewFollowUpTimeout.String() {
		t.Fatalf("durations %s %s", first.QuietPeriod, first.FollowUpTimeout)
	}
	if first.AuthorInclude == nil || first.RequiredChecks == nil || first.SlicePolicy.Perspectives == nil {
		t.Fatal("empty lists must render as arrays, not null")
	}
	if first.OwnAuthorRepositories == nil || len(first.OwnAuthorRepositories) != 0 {
		t.Fatalf("own_author_repositories should default to an empty array, got %#v", first.OwnAuthorRepositories)
	}
}

func TestReviewResponsibilityRejectsInvalidInput(t *testing.T) {
	cases := map[string]func(*ReviewResponsibilityInput){
		"unknown skill":   func(in *ReviewResponsibilityInput) { in.ProfileSkill = "nope" },
		"empty skill":     func(in *ReviewResponsibilityInput) { in.ProfileSkill = "" },
		"no repositories": func(in *ReviewResponsibilityInput) { in.Repositories = nil },
		"owner wildcard":  func(in *ReviewResponsibilityInput) { in.Repositories = []string{"acme/*"} },
		"no slash":        func(in *ReviewResponsibilityInput) { in.Repositories = []string{"acme"} },
		"dot dot":         func(in *ReviewResponsibilityInput) { in.Repositories = []string{"acme/.."} },
		"path traversal":  func(in *ReviewResponsibilityInput) { in.Repositories = []string{"acme/widgets/../x"} },
		"space":           func(in *ReviewResponsibilityInput) { in.Repositories = []string{"acme/wid gets"} },
		"url":             func(in *ReviewResponsibilityInput) { in.Repositories = []string{"https://github.com/acme/widgets"} },
		"blank entry":     func(in *ReviewResponsibilityInput) { in.Repositories = []string{"acme/widgets", " "} },
		"own author outside": func(in *ReviewResponsibilityInput) {
			in.OwnAuthorRepositories = []string{"acme/other"}
		},
		"own author wildcard": func(in *ReviewResponsibilityInput) {
			in.OwnAuthorRepositories = []string{"acme/*"}
		},
		"unparsable quiet":    func(in *ReviewResponsibilityInput) { in.QuietPeriod = "soon" },
		"negative quiet":      func(in *ReviewResponsibilityInput) { in.QuietPeriod = "-1m" },
		"quiet over max":      func(in *ReviewResponsibilityInput) { in.QuietPeriod = (MaxReviewDuration + time.Second).String() },
		"follow-up too short": func(in *ReviewResponsibilityInput) { in.FollowUpTimeout = "0s" },
		"follow-up over max":  func(in *ReviewResponsibilityInput) { in.FollowUpTimeout = (MaxReviewDuration + time.Hour).String() },
		"unknown stack":       func(in *ReviewResponsibilityInput) { in.StackPolicy = "whenever" },
		"unspecified stack":   func(in *ReviewResponsibilityInput) { in.StackPolicy = "unspecified" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			h := newReviewHarness(t)
			in := validInput()
			mutate(&in)
			if _, err := h.svc.CreateReviewResponsibility(t.Context(), h.alice, "worker", in); !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v", err)
			}
			if len(h.store.recs) != 0 {
				t.Fatal("an invalid body was stored")
			}
		})
	}
}

func TestReviewResponsibilityUnavailableWithoutSkillsOrStore(t *testing.T) {
	h := newReviewHarness(t)
	noSkills := New(Config{Bots: &testBots{rec: &pb.BotRecord{Id: "worker", Owner: "user:alice"}}, Reviews: h.store})
	if _, err := noSkills.CreateReviewResponsibility(t.Context(), h.alice, "worker", validInput()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("no skill registry: %v", err)
	}
	noStore := New(Config{Bots: &testBots{rec: &pb.BotRecord{Id: "worker", Owner: "user:alice"}}})
	if _, err := noStore.ReviewResponsibilities(t.Context(), h.alice, "worker"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("no store: %v", err)
	}
}

func TestReviewResponsibilityPerOwnerBoundSurfacesAsInvalid(t *testing.T) {
	h := newReviewHarness(t)
	for range reviewTestOwnerLimit {
		h.create(t)
	}
	if _, err := h.svc.CreateReviewResponsibility(t.Context(), h.alice, "worker", validInput()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("over the bound: %v", err)
	}
}

func TestReviewResponsibilityUpdateIsRevisionChecked(t *testing.T) {
	h := newReviewHarness(t)
	created := h.create(t)
	quiet := "45m"
	stale := created.Revision + 1
	for name, rev := range map[string]*uint64{"missing": nil, "stale": &stale} {
		calls := h.store.calls
		if _, err := h.svc.UpdateReviewResponsibility(t.Context(), h.alice, "worker", created.ID, ReviewResponsibilityPatch{QuietPeriod: &quiet, Revision: rev}); !errors.Is(err, ErrConflict) {
			t.Fatalf("%s revision: %v", name, err)
		}
		if h.store.calls != calls+1 {
			t.Fatalf("%s revision wrote: %d calls", name, h.store.calls-calls)
		}
	}
	current := created.Revision
	repos, skill := []string{"acme/only"}, "other-review"
	got, err := h.svc.UpdateReviewResponsibility(t.Context(), h.alice, "worker", created.ID, ReviewResponsibilityPatch{QuietPeriod: &quiet, Repositories: &repos, ProfileSkill: &skill, Revision: &current})
	if err != nil {
		t.Fatal(err)
	}
	if got.QuietPeriod != "45m0s" || got.ProfileSkill != "other-review" || got.ProfileVersion != "0.4.0" || !slices.Equal(got.Repositories, repos) || got.Revision != current+1 {
		t.Fatalf("patched view %+v", got)
	}
	if got.FollowUpTimeout != created.FollowUpTimeout || got.Mode != "shadow" {
		t.Fatalf("an unnamed field moved: %+v", got)
	}
	if _, err := h.svc.UpdateReviewResponsibility(t.Context(), h.alice, "worker", created.ID, ReviewResponsibilityPatch{Revision: &current}); !errors.Is(err, ErrConflict) {
		t.Fatalf("replayed revision: %v", err)
	}
	bad := "nope"
	next := got.Revision
	if _, err := h.svc.UpdateReviewResponsibility(t.Context(), h.alice, "worker", created.ID, ReviewResponsibilityPatch{ProfileSkill: &bad, Revision: &next}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown skill on patch: %v", err)
	}
	wild := []string{"acme/*"}
	if _, err := h.svc.UpdateReviewResponsibility(t.Context(), h.alice, "worker", created.ID, ReviewResponsibilityPatch{Repositories: &wild, Revision: &next}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("wildcard on patch: %v", err)
	}
	if h.store.recs[created.ID].Revision != next {
		t.Fatal("a refused patch changed the record")
	}
}

func TestReviewResponsibilityDeleteIsRevisionChecked(t *testing.T) {
	h := newReviewHarness(t)
	created := h.create(t)
	if err := h.svc.DeleteReviewResponsibility(t.Context(), h.alice, "worker", created.ID, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("missing revision: %v", err)
	}
	stale := created.Revision + 5
	if err := h.svc.DeleteReviewResponsibility(t.Context(), h.alice, "worker", created.ID, &stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	if len(h.store.recs) != 1 {
		t.Fatal("a refused delete removed the record")
	}
	if err := h.svc.DeleteReviewResponsibility(t.Context(), h.alice, "worker", created.ID, &created.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.ReviewResponsibility(t.Context(), h.alice, "worker", created.ID); !errors.Is(err, bots.ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestReviewModeRecordsCutoverAndRollbackAndNothingElse(t *testing.T) {
	h := newReviewHarness(t)
	created := h.create(t)
	before := proto.Clone(h.store.recs[created.ID]).(*pb.ReviewResponsibility)

	rev := created.Revision
	active, err := h.svc.SetReviewMode(t.Context(), h.alice, "worker", created.ID, ReviewModeChange{Mode: "active", Reason: "  shadow matched legacy on 40 heads ", Revision: &rev})
	if err != nil {
		t.Fatal(err)
	}
	if active.Mode != "active" || active.ModeChangedBy != "user:alice" || active.ModeReason != "shadow matched legacy on 40 heads" || active.ModeChangedAt != reviewTestNow.Format(rfc3339) || active.Revision != rev+1 {
		t.Fatalf("cutover view %+v", active)
	}
	after := h.store.recs[created.ID]
	want := proto.Clone(before).(*pb.ReviewResponsibility)
	want.Mode, want.ModeChangedBy, want.ModeChangedAt, want.ModeReason, want.Revision = pb.ReviewMode_REVIEW_MODE_ACTIVE, "user:alice", timestamppb.New(reviewTestNow), "shadow matched legacy on 40 heads", rev+1
	if !proto.Equal(after, want) {
		t.Fatalf("cutover changed more than the mode fields:\n got %v\nwant %v", after, want)
	}

	rev = active.Revision
	back, err := h.svc.SetReviewMode(t.Context(), h.alice, "worker", created.ID, ReviewModeChange{Mode: "shadow", Reason: "rollback: duplicate noise", Revision: &rev})
	if err != nil {
		t.Fatal(err)
	}
	if back.Mode != "shadow" || back.ModeReason != "rollback: duplicate noise" || back.ModeChangedBy != "user:alice" || back.Revision != rev+1 {
		t.Fatalf("rollback view %+v", back)
	}
}

func TestReviewModeRefusals(t *testing.T) {
	h := newReviewHarness(t)
	created := h.create(t)
	rev, stale := created.Revision, created.Revision+1
	cases := map[string]struct {
		body ReviewModeChange
		want error
	}{
		"stale revision":   {ReviewModeChange{Mode: "active", Reason: "go", Revision: &stale}, ErrConflict},
		"missing revision": {ReviewModeChange{Mode: "active", Reason: "go"}, ErrConflict},
		"no reason":        {ReviewModeChange{Mode: "active", Revision: &rev}, ErrInvalid},
		"blank reason":     {ReviewModeChange{Mode: "active", Reason: " \t ", Revision: &rev}, ErrInvalid},
		"long reason":      {ReviewModeChange{Mode: "active", Reason: strings.Repeat("x", MaxReviewReasonBytes+1), Revision: &rev}, ErrInvalid},
		"control reason":   {ReviewModeChange{Mode: "active", Reason: "line\nbreak", Revision: &rev}, ErrInvalid},
		"unknown mode":     {ReviewModeChange{Mode: "paused", Reason: "go", Revision: &rev}, ErrInvalid},
		"unspecified mode": {ReviewModeChange{Mode: "unspecified", Reason: "go", Revision: &rev}, ErrInvalid},
		"same mode":        {ReviewModeChange{Mode: "shadow", Reason: "go", Revision: &rev}, ErrInvalid},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := h.svc.SetReviewMode(t.Context(), h.alice, "worker", created.ID, tc.body); !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
			if h.store.recs[created.ID].Revision != created.Revision {
				t.Fatal("a refused mode change wrote")
			}
		})
	}
	if _, err := h.svc.SetReviewMode(t.Context(), h.alice, "worker", "rr-missing", ReviewModeChange{Mode: "active", Reason: "go", Revision: &rev}); !errors.Is(err, bots.ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
}

func TestReviewResponsibilitiesAreScopedToTheirBot(t *testing.T) {
	h := newReviewHarness(t)
	created := h.create(t)
	h.store.recs["rr-other"] = &pb.ReviewResponsibility{Id: "rr-other", Owner: "user:alice", BotId: "elsewhere", Revision: 1}
	rows, err := h.svc.ReviewResponsibilities(t.Context(), h.alice, "worker")
	if err != nil || len(rows) != 1 || rows[0].ID != created.ID {
		t.Fatalf("rows %v err %v", rows, err)
	}
	if _, err := h.svc.ReviewResponsibility(t.Context(), h.alice, "worker", "rr-other"); !errors.Is(err, bots.ErrNotFound) {
		t.Fatalf("another bot's record: %v", err)
	}
}

func TestReviewScheduleCreateWritesTheScheduleAfterTheResponsibility(t *testing.T) {
	h := newReviewHarness(t)
	in := validInput()
	in.RulesPaths = []string{"docs/rules.md", "docs/more.md"}
	got, err := h.svc.CreateReviewResponsibility(t.Context(), h.alice, "worker", in)
	if err != nil {
		t.Fatal(err)
	}
	sched := h.store.sched[got.ID]
	if sched == nil || sched.cadence != DefaultReviewDiscoverySchedule || !sched.enabled || sched.owner != "user:alice" || sched.bot != "worker" || !slices.Equal(sched.rules, in.RulesPaths) {
		t.Fatalf("schedule %+v", sched)
	}
	if got.Schedule == nil || got.Schedule.State != "scheduled" {
		t.Fatalf("view omits the schedule: %+v", got.Schedule)
	}
	in.Schedule = "*/30 * * * *"
	other, err := h.svc.CreateReviewResponsibility(t.Context(), h.alice, "worker", in)
	if err != nil || h.store.sched[other.ID].cadence != "*/30 * * * *" {
		t.Fatalf("cadence not honoured: %v", err)
	}
}

func TestReviewScheduleCreateRefusesBadScheduleInputBeforeAnyWrite(t *testing.T) {
	h := newReviewHarness(t)
	for name, mutate := range map[string]func(*ReviewResponsibilityInput){
		"no rules":  func(in *ReviewResponsibilityInput) { in.RulesPaths = nil },
		"bad rules": func(in *ReviewResponsibilityInput) { in.RulesPaths = []string{"../x"} },
		"bad cron":  func(in *ReviewResponsibilityInput) { in.Schedule = "bad" },
	} {
		in := validInput()
		mutate(&in)
		if _, err := h.svc.CreateReviewResponsibility(t.Context(), h.alice, "worker", in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if len(h.store.recs) != 0 || len(h.store.sched) != 0 || h.store.schedCalls != 0 {
		t.Fatalf("a refused create wrote: %d records, %d schedules", len(h.store.recs), len(h.store.sched))
	}
}

func TestReviewScheduleFailureAfterCreateIsLoudAndRepairable(t *testing.T) {
	h := newReviewHarness(t)
	h.store.failReconcile = fmt.Errorf("%w: raft down", ErrUnavailable)
	_, err := h.svc.CreateReviewResponsibility(t.Context(), h.alice, "worker", validInput())
	if !errors.Is(err, ErrUnavailable) || len(h.store.recs) != 1 {
		t.Fatalf("outage not surfaced: %v", err)
	}
	var id string
	for id = range h.store.recs {
		break
	}
	if !strings.Contains(err.Error(), id) || !strings.Contains(err.Error(), "PATCH") {
		t.Fatalf("error does not name the responsibility and repair: %v", err)
	}
	view, err := h.svc.ReviewResponsibility(t.Context(), h.alice, "worker", id)
	if err != nil || view.Schedule == nil || view.Schedule.State != "missing" {
		t.Fatalf("a responsibility with no schedule must say so: %+v %v", view.Schedule, err)
	}
	h.store.failReconcile = nil
	rev := view.Revision
	if _, err = h.svc.UpdateReviewResponsibility(t.Context(), h.alice, "worker", id, ReviewResponsibilityPatch{Revision: &rev}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a repair without cadence and rules must say what it needs: %v", err)
	}
	rules, cadence := []string{"docs/rules.md"}, "@every 15m"
	rev = h.store.recs[id].Revision
	fixed, err := h.svc.UpdateReviewResponsibility(t.Context(), h.alice, "worker", id, ReviewResponsibilityPatch{Schedule: &cadence, RulesPaths: &rules, Revision: &rev})
	if err != nil || fixed.Schedule.State != "scheduled" {
		t.Fatalf("repair failed: %+v %v", fixed.Schedule, err)
	}
}

func TestReviewScheduleUpdateAndModeKeepTheScheduleInStep(t *testing.T) {
	h := newReviewHarness(t)
	created := h.create(t)
	cadence, rules := "*/20 * * * *", []string{"docs/new.md"}
	rev := created.Revision
	updated, err := h.svc.UpdateReviewResponsibility(t.Context(), h.alice, "worker", created.ID, ReviewResponsibilityPatch{Schedule: &cadence, RulesPaths: &rules, Revision: &rev})
	if err != nil {
		t.Fatal(err)
	}
	if s := h.store.sched[created.ID]; s.cadence != cadence || !slices.Equal(s.rules, rules) || updated.Schedule.State != "scheduled" {
		t.Fatalf("update did not reach the schedule: %+v", s)
	}
	quiet := "45m"
	rev = updated.Revision
	kept, err := h.svc.UpdateReviewResponsibility(t.Context(), h.alice, "worker", created.ID, ReviewResponsibilityPatch{QuietPeriod: &quiet, Revision: &rev})
	if err != nil || h.store.sched[created.ID].cadence != cadence || kept.Schedule.RulesPaths[0] != "docs/new.md" {
		t.Fatalf("an unrelated edit disturbed the schedule: %v", err)
	}
	rev = kept.Revision
	active, err := h.svc.SetReviewMode(t.Context(), h.alice, "worker", created.ID, ReviewModeChange{Mode: "active", Reason: "cutover", Revision: &rev})
	if err != nil || active.Schedule.State != "paused" || h.store.sched[created.ID].enabled {
		t.Fatalf("active mode must pause the discovery schedule: %+v %v", active.Schedule, err)
	}
	rev = active.Revision
	back, err := h.svc.SetReviewMode(t.Context(), h.alice, "worker", created.ID, ReviewModeChange{Mode: "shadow", Reason: "rollback", Revision: &rev})
	if err != nil || back.Schedule.State != "scheduled" {
		t.Fatalf("rollback must resume it: %+v %v", back.Schedule, err)
	}
}

func TestReviewScheduleRefusedUpdateLeavesRecordAndScheduleAlone(t *testing.T) {
	h := newReviewHarness(t)
	created := h.create(t)
	bad, rev := "bad", created.Revision
	if _, err := h.svc.UpdateReviewResponsibility(t.Context(), h.alice, "worker", created.ID, ReviewResponsibilityPatch{Schedule: &bad, Revision: &rev}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad cadence: %v", err)
	}
	empty := []string{}
	if _, err := h.svc.UpdateReviewResponsibility(t.Context(), h.alice, "worker", created.ID, ReviewResponsibilityPatch{RulesPaths: &empty, Revision: &rev}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty rules: %v", err)
	}
	if h.store.recs[created.ID].Revision != rev || h.store.schedCalls != 1 {
		t.Fatal("a refused edit wrote")
	}
	h.store.failReconcile = fmt.Errorf("%w: raft down", ErrUnavailable)
	quiet := "45m"
	_, err := h.svc.UpdateReviewResponsibility(t.Context(), h.alice, "worker", created.ID, ReviewResponsibilityPatch{QuietPeriod: &quiet, Revision: &rev})
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "repair") || h.store.recs[created.ID].Revision != rev+1 {
		t.Fatalf("a failed schedule write after the save must be loud: %v", err)
	}
}

func TestReviewScheduleDeleteRemovesItFirstAndRetries(t *testing.T) {
	h := newReviewHarness(t)
	created := h.create(t)
	stale := created.Revision + 3
	if err := h.svc.DeleteReviewResponsibility(t.Context(), h.alice, "worker", created.ID, &stale); !errors.Is(err, ErrConflict) || h.store.sched[created.ID] == nil {
		t.Fatalf("a stale delete touched the schedule: %v", err)
	}
	h.store.failRemove = fmt.Errorf("%w: raft down", ErrUnavailable)
	if err := h.svc.DeleteReviewResponsibility(t.Context(), h.alice, "worker", created.ID, &created.Revision); !errors.Is(err, ErrUnavailable) || len(h.store.recs) != 1 {
		t.Fatalf("responsibility deleted while its schedule remained: %v", err)
	}
	h.store.failRemove = nil
	if err := h.svc.DeleteReviewResponsibility(t.Context(), h.alice, "worker", created.ID, &created.Revision); err != nil {
		t.Fatal(err)
	}
	if len(h.store.recs) != 0 || len(h.store.sched) != 0 {
		t.Fatalf("delete left state behind: %d records, %d schedules", len(h.store.recs), len(h.store.sched))
	}
	// A delete that lost the race after the schedule went leaves a visible idle record that a retry removes.
	again := h.create(t)
	delete(h.store.sched, again.ID)
	if err := h.svc.DeleteReviewResponsibility(t.Context(), h.alice, "worker", again.ID, &again.Revision); err != nil || len(h.store.recs) != 0 {
		t.Fatalf("delete with the schedule already gone: %v", err)
	}
}

func TestReviewScheduleNeverTouchesAnotherOwnersSchedule(t *testing.T) {
	h := newReviewHarness(t)
	created := h.create(t)
	h.store.sched[created.ID].owner = "user:mallory"
	rev := created.Revision
	quiet := "45m"
	if _, err := h.svc.UpdateReviewResponsibility(t.Context(), h.alice, "worker", created.ID, ReviewResponsibilityPatch{QuietPeriod: &quiet, Revision: &rev}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("update reached a foreign schedule: %v", err)
	}
	rev = h.store.recs[created.ID].Revision
	if err := h.svc.DeleteReviewResponsibility(t.Context(), h.alice, "worker", created.ID, &rev); !errors.Is(err, ErrForbidden) || h.store.sched[created.ID] == nil {
		t.Fatalf("delete removed a foreign schedule: %v", err)
	}
}

func TestReviewDecisionsAreBoundedOrderedAndBoundToTheOwner(t *testing.T) {
	h := newReviewHarness(t)
	created := h.create(t)
	head := strings.Repeat("a", 40)
	var logged []*pb.ReviewDecision
	for i := range MaxReviewDecisionsListed {
		logged = append(logged, &pb.ReviewDecision{ResponsibilityId: created.ID, Repository: "acme/widgets", PrNumber: uint64(i%7 + 1), HeadSha: head, BaseSha: head, EvaluatedAt: timestamppb.New(reviewTestNow.Add(-time.Duration(i%5) * time.Minute))})
	}
	h.store.decisions = map[string][]*pb.ReviewDecision{created.ID: logged}
	rows, err := h.svc.ReviewDecisions(t.Context(), h.alice, "worker", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != MaxReviewDecisionsListed {
		t.Fatalf("got %d rows, want %d", len(rows), MaxReviewDecisionsListed)
	}
	if !slices.IsSortedFunc(rows, func(a, b ReviewDecisionView) int {
		return cmp.Or(strings.Compare(b.EvaluatedAt, a.EvaluatedAt), cmp.Compare(a.PR, b.PR))
	}) {
		t.Fatal("rows are not newest first, then by PR")
	}
	slices.Reverse(logged)
	again, err := h.svc.ReviewDecisions(t.Context(), h.alice, "worker", created.ID)
	if err != nil || !reflect.DeepEqual(again, rows) {
		t.Fatalf("the same log rendered differently: %v", err)
	}

	h.store.decisions[created.ID] = append(logged, logged[0])
	if _, err := h.svc.ReviewDecisions(t.Context(), h.alice, "worker", created.ID); err == nil {
		t.Fatal("a log over the bound must fail rather than be cut at an arbitrary row")
	}

	// The same ID held by another owner on the same bot is invisible to alice.
	other := proto.Clone(h.store.recs[created.ID]).(*pb.ReviewResponsibility)
	other.Id, other.Owner = "rr-other", "user:bob"
	h.store.recs[other.Id] = other
	h.store.decisions[other.Id] = []*pb.ReviewDecision{{ResponsibilityId: other.Id, Repository: "bob/secret", PrNumber: 1, HeadSha: head, BaseSha: head, EvaluatedAt: timestamppb.New(reviewTestNow)}}
	if rows, err := h.svc.ReviewDecisions(t.Context(), h.alice, "worker", other.Id); !errors.Is(err, bots.ErrNotFound) || len(rows) != 0 {
		t.Fatalf("another owner's decisions: %v, %v", rows, err)
	}
	if _, err := h.svc.ReviewDecisions(t.Context(), h.alice, "worker", "rr-absent"); !errors.Is(err, bots.ErrNotFound) {
		t.Fatalf("missing responsibility: %v", err)
	}
}

func TestReviewModeHistoryIsBoundedOrderedAndBoundToTheOwner(t *testing.T) {
	h := newReviewHarness(t)
	created := h.create(t)
	var logged []*pb.ReviewModeChange
	for i := range MaxReviewModeHistoryListed {
		from, to := pb.ReviewMode_REVIEW_MODE_SHADOW, pb.ReviewMode_REVIEW_MODE_ACTIVE
		if i%2 == 1 {
			from, to = to, from
		}
		logged = append(logged, &pb.ReviewModeChange{ResponsibilityId: created.ID, From: from, To: to, Actor: "user:alice", Reason: "go", Revision: uint64(i + 2), Sequence: uint64(i + 1), At: timestamppb.New(reviewTestNow.Add(time.Duration(i) * time.Minute))})
	}
	h.store.history = map[string][]*pb.ReviewModeChange{created.ID: logged}
	rows, err := h.svc.ReviewModeHistory(t.Context(), h.alice, "worker", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != MaxReviewModeHistoryListed {
		t.Fatalf("got %d rows, want %d", len(rows), MaxReviewModeHistoryListed)
	}
	if !slices.IsSortedFunc(rows, func(a, b ReviewModeHistoryView) int { return cmp.Compare(b.Sequence, a.Sequence) }) {
		t.Fatal("rows are not newest first")
	}
	if first := rows[0]; first.From != "active" || first.To != "shadow" || first.Actor != "user:alice" || first.Revision != uint64(MaxReviewModeHistoryListed+1) || first.At != reviewTestNow.Add(time.Duration(MaxReviewModeHistoryListed-1)*time.Minute).Format(time.RFC3339Nano) {
		t.Fatalf("newest row lost fields: %+v", first)
	}
	slices.Reverse(logged)
	again, err := h.svc.ReviewModeHistory(t.Context(), h.alice, "worker", created.ID)
	if err != nil || !reflect.DeepEqual(again, rows) {
		t.Fatalf("the same history rendered differently: %v", err)
	}

	h.store.history[created.ID] = append(logged, logged[0])
	if _, err := h.svc.ReviewModeHistory(t.Context(), h.alice, "worker", created.ID); err == nil {
		t.Fatal("a history over the bound must fail rather than be cut at an arbitrary row")
	}

	other := proto.Clone(h.store.recs[created.ID]).(*pb.ReviewResponsibility)
	other.Id, other.Owner = "rr-other", "user:bob"
	h.store.recs[other.Id] = other
	h.store.history[other.Id] = []*pb.ReviewModeChange{{ResponsibilityId: other.Id, Actor: "user:bob", Sequence: 1}}
	if rows, err := h.svc.ReviewModeHistory(t.Context(), h.alice, "worker", other.Id); !errors.Is(err, bots.ErrNotFound) || len(rows) != 0 {
		t.Fatalf("another owner's history: %v, %v", rows, err)
	}
	if _, err := h.svc.ReviewModeHistory(t.Context(), h.alice, "worker", "rr-absent"); !errors.Is(err, bots.ErrNotFound) {
		t.Fatalf("missing responsibility: %v", err)
	}
}

func TestReviewCutoverThenRollbackDemoWithReadbackAfterEachStep(t *testing.T) {
	h := newReviewHarness(t)
	ctx := t.Context()
	created := h.create(t)
	readback := func(label string) ReviewResponsibilityView {
		t.Helper()
		v, err := h.svc.ReviewResponsibility(ctx, h.alice, "worker", created.ID)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		return v
	}
	if v := readback("start"); v.Mode != "shadow" || v.Schedule.State != "scheduled" || v.ModeChangedBy != "" {
		t.Fatalf("a new responsibility must start in shadow with a running schedule: %+v", v)
	}

	rev := created.Revision
	if _, err := h.svc.SetReviewMode(ctx, h.alice, "worker", created.ID, ReviewModeChange{Mode: "active", Reason: "shadow agreed on every legacy case", Revision: &rev}); err != nil {
		t.Fatal(err)
	}
	cut := readback("after cutover")
	if cut.Mode != "active" || cut.ModeChangedBy != "user:alice" || cut.ModeReason != "shadow agreed on every legacy case" || cut.ModeChangedAt != reviewTestNow.Format(rfc3339) || cut.Schedule.State != "paused" || cut.Revision != rev+1 {
		t.Fatalf("cutover readback %+v", cut)
	}

	rev = cut.Revision
	if _, err := h.svc.SetReviewMode(ctx, h.alice, "worker", created.ID, ReviewModeChange{Mode: "shadow", Reason: "rollback: native reviewer missed a head", Revision: &rev}); err != nil {
		t.Fatal(err)
	}
	back := readback("after rollback")
	if back.Mode != "shadow" || back.ModeReason != "rollback: native reviewer missed a head" || back.ModeChangedBy != "user:alice" || back.Schedule.State != "scheduled" || back.Revision != rev+1 {
		t.Fatalf("rollback readback %+v", back)
	}
	if !slices.Equal(back.Repositories, created.Repositories) || back.ProfileVersion != created.ProfileVersion || back.QuietPeriod != created.QuietPeriod {
		t.Fatalf("cutover and rollback changed more than the mode: %+v vs %+v", back, created)
	}
}
