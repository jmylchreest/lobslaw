package console

import (
	"context"
	"errors"
	"fmt"
	"iter"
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

type fakeReviews struct {
	recs  map[string]*pb.ReviewResponsibility
	calls int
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

func (f fakeSkills) ProfileVersion(name string) (string, bool) { v, ok := f[name]; return v, ok }

type reviewHarness struct {
	svc    *Service
	store  *fakeReviews
	alice  *types.Claims
	bob    *types.Claims
	skills fakeSkills
}

func newReviewHarness(t *testing.T) *reviewHarness {
	t.Helper()
	h := &reviewHarness{store: &fakeReviews{recs: map[string]*pb.ReviewResponsibility{}}, alice: &types.Claims{UserID: "alice"}, bob: &types.Claims{UserID: "bob"}, skills: fakeSkills{"pr-review": "1.2.0", "other-review": "0.4.0"}}
	botStore := &testBots{rec: &pb.BotRecord{Id: "worker", Owner: "user:alice", Revision: 3}}
	h.svc = New(Config{Bots: botStore, Reviews: h.store, ReviewSkills: h.skills, Now: func() time.Time { return reviewTestNow }})
	return h
}

func validInput() ReviewResponsibilityInput {
	return ReviewResponsibilityInput{Repositories: []string{"Acme/Widgets", "acme/gears"}, ProfileSkill: "pr-review"}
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
	before := h.store.calls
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
	if h.store.calls != before {
		t.Fatalf("a refused caller reached the store %d times", h.store.calls-before)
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
}

func TestReviewResponsibilityRejectsInvalidInput(t *testing.T) {
	cases := map[string]func(*ReviewResponsibilityInput){
		"unknown skill":       func(in *ReviewResponsibilityInput) { in.ProfileSkill = "nope" },
		"empty skill":         func(in *ReviewResponsibilityInput) { in.ProfileSkill = "" },
		"no repositories":     func(in *ReviewResponsibilityInput) { in.Repositories = nil },
		"owner wildcard":      func(in *ReviewResponsibilityInput) { in.Repositories = []string{"acme/*"} },
		"no slash":            func(in *ReviewResponsibilityInput) { in.Repositories = []string{"acme"} },
		"dot dot":             func(in *ReviewResponsibilityInput) { in.Repositories = []string{"acme/.."} },
		"path traversal":      func(in *ReviewResponsibilityInput) { in.Repositories = []string{"acme/widgets/../x"} },
		"space":               func(in *ReviewResponsibilityInput) { in.Repositories = []string{"acme/wid gets"} },
		"url":                 func(in *ReviewResponsibilityInput) { in.Repositories = []string{"https://github.com/acme/widgets"} },
		"blank entry":         func(in *ReviewResponsibilityInput) { in.Repositories = []string{"acme/widgets", " "} },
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
