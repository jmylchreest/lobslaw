package memory

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// nthHead is a distinct head of pull request pr, so each completed head gets its own marker.
func nthHead(pr uint64, n int) ReviewKey {
	k := testReviewKey()
	k.PRNumber, k.HeadSHA = pr, fmt.Sprintf("%040x", n+1)
	return k
}

// historyMarker is a well-formed head-complete marker completed at the given time.
func historyMarker(key ReviewKey, at time.Time) *pb.ReviewReceipt {
	r := testReceipt(key, reviewHeadCompleteSlice, pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE)
	r.Perspective, r.CoveredPaths, r.CreatedAt = "head", []string{"slice-a", "slice-b"}, timestamppb.New(at)
	return r
}

func putHistoryMarker(t *testing.T, store *ReviewStateStore, key ReviewKey, at time.Time) {
	t.Helper()
	if _, err := store.PutReceipt(t.Context(), historyMarker(key, at)); err != nil {
		t.Fatal(err)
	}
}

// storedKeys counts a bucket's keys with a given prefix, so a bounded read cannot hide a missing prune.
func storedKeys(t *testing.T, svc *Service, bucket, prefix string) int {
	t.Helper()
	n := 0
	if err := svc.store.ForEachPrefix(bucket, prefix, func(string, []byte) error { n++; return nil }); err != nil {
		t.Fatal(err)
	}
	return n
}

func heads(t *testing.T, store *ReviewStateStore, owner string, pr uint64) []*pb.ReviewHeadEntry {
	t.Helper()
	return collectReview(t, store.PRHeads(t.Context(), owner, testReviewBot, testReviewRepo, pr))
}

func modes(t *testing.T, store *ReviewStateStore, id string) []*pb.ReviewModeChange {
	t.Helper()
	return collectReview(t, store.ModeHistory(t.Context(), testReviewOwner, testReviewBot, id))
}

// switchMode saves a responsibility into mode to, recorded by the owner at the given time.
func switchMode(t *testing.T, store *ReviewStateStore, rec *pb.ReviewResponsibility, to pb.ReviewMode, at time.Time) *pb.ReviewResponsibility {
	t.Helper()
	next := proto.Clone(rec).(*pb.ReviewResponsibility)
	next.Mode, next.ModeChangedBy, next.ModeChangedAt, next.ModeReason = to, testReviewOwner, timestamppb.New(at), "because "+to.String()
	saved, err := store.SaveResponsibility(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func activeResponsibility(t *testing.T, store *ReviewStateStore, id string) *pb.ReviewResponsibility {
	t.Helper()
	saved, err := store.SaveResponsibility(t.Context(), testResponsibility(id))
	if err != nil {
		t.Fatal(err)
	}
	return switchMode(t, store, saved, pb.ReviewMode_REVIEW_MODE_ACTIVE, testReviewTime)
}

func historyIntent(rec *pb.ReviewResponsibility, round uint32) *pb.ReviewPostIntent {
	k := testReviewKey()
	return &pb.ReviewPostIntent{
		Owner: rec.Owner, BotId: rec.BotId, Repository: k.Repository, PrNumber: k.PRNumber, HeadSha: k.HeadSHA, BaseSha: k.BaseSHA,
		ProfileSkill: rec.ProfileSkill, ProfileVersion: rec.ProfileVersion, ResponsibilityId: rec.Id, Round: round,
		ResponsibilityRevision: rec.Revision, State: pb.ReviewPostState_REVIEW_POST_STATE_PENDING, CreatedAt: timestamppb.New(testReviewTime),
	}
}

func TestReviewHistoryIsRefusedAndAbsentBelow14(t *testing.T) {
	t.Parallel()
	svc, store := newReviewStack(t, 13)
	active := activeResponsibility(t, store, "r1")
	intent := historyIntent(active, 0)
	if _, err := store.PutPostIntent(t.Context(), intent); err == nil || !strings.Contains(err.Error(), "requires active data contract 14") {
		t.Fatalf("post intent below 14: %v", err)
	}
	roundMarker := historyMarker(nthHead(7, 1), testReviewTime)
	roundMarker.Round = 1
	if _, err := store.PutReceipt(t.Context(), roundMarker); err == nil || !strings.Contains(err.Error(), "requires active data contract 14") {
		t.Fatalf("receipt round below 14: %v", err)
	}
	for _, bucket := range reviewHistoryBuckets {
		if _, err := svc.store.Get(bucket, "x"); err == nil || IsNotFound(err) {
			t.Fatalf("bucket %s exists below 14: %v", bucket, err)
		}
		if !bucketAbsent(bucket, 13) || bucketAbsent(bucket, 14) {
			t.Fatalf("bucket %s presence does not follow the contract", bucket)
		}
	}
	putHistoryMarker(t, store, nthHead(7, 2), testReviewTime)
	if got := heads(t, store, testReviewOwner, 7); len(got) != 0 {
		t.Fatalf("heads indexed below 14: %v", got)
	}
	if got := modes(t, store, "r1"); len(got) != 0 {
		t.Fatalf("mode history below 14: %v", got)
	}
	if _, err := store.PostIntent(t.Context(), testReviewOwner, testReviewBot, ReviewPostKeyOf(intent)); !errors.Is(err, ErrReviewNotFound) {
		t.Fatalf("post intent read below 14: %v", err)
	}
}

// TestReviewHistoryBelow14AppliesLikeContract12 runs one script at 12 and at 13 and compares every stored plaintext, as 13 added no review state semantics.
func TestReviewHistoryBelow14AppliesLikeContract12(t *testing.T) {
	t.Parallel()
	script := func(store *ReviewStateStore) {
		rec := activeResponsibility(t, store, "r1")
		switchMode(t, store, rec, pb.ReviewMode_REVIEW_MODE_SHADOW, testReviewTime.Add(time.Hour))
		for i := range 3 {
			putHistoryMarker(t, store, nthHead(7, i), testReviewTime.Add(time.Duration(i)*time.Minute))
		}
		if _, err := store.PutReceipt(t.Context(), testReceipt(testReviewKey(), "s1", pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL)); err != nil {
			t.Fatal(err)
		}
		if err := store.AppendDecision(t.Context(), testReviewDecision("r1", testReviewTime)); err != nil {
			t.Fatal(err)
		}
	}
	dump := func(active uint32) map[string][]byte {
		svc, store := newReviewStack(t, active)
		script(store)
		out := map[string][]byte{}
		for _, bucket := range allBuckets {
			if bucketAbsent(bucket, active) || bucket == BucketRaftMeta || bucket == BucketAuditEntries {
				continue
			}
			if err := svc.store.ForEach(bucket, func(k string, v []byte) error { out[bucket+"/"+k] = bytes.Clone(v); return nil }); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	at12, at13 := dump(12), dump(13)
	if len(at12) == 0 || !maps.EqualFunc(at12, at13, bytes.Equal) {
		t.Fatalf("below 14 the stored state differs between contracts 12 and 13: %d vs %d records", len(at12), len(at13))
	}
}

func TestReviewHeadIndexIsWrittenWhenAMarkerIsApplied(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 14)
	first, second := nthHead(7, 1), nthHead(7, 2)
	putHistoryMarker(t, store, first, testReviewTime)
	putHistoryMarker(t, store, second, testReviewTime.Add(time.Hour))
	putHistoryMarker(t, store, nthHead(8, 1), testReviewTime)
	got := heads(t, store, testReviewOwner, 7)
	if len(got) != 2 || got[0].HeadSha != second.HeadSHA || got[1].HeadSha != first.HeadSHA {
		t.Fatalf("heads not newest first: %v", got)
	}
	if e := got[1]; e.Owner != first.Owner || e.BotId != first.BotID || e.Repository != first.Repository || e.PrNumber != 7 || e.BaseSha != first.BaseSHA ||
		e.ProfileSkill != first.ProfileSkill || e.ProfileVersion != first.ProfileVersion || !e.CompletedAt.AsTime().Equal(testReviewTime) || e.Round != 0 {
		t.Fatalf("entry %v", e)
	}
	// A second apply of the same marker keeps the first record and adds no entry.
	putHistoryMarker(t, store, first, testReviewTime.Add(24*time.Hour))
	if again := heads(t, store, testReviewOwner, 7); len(again) != 2 || !proto.Equal(again[1], got[1]) {
		t.Fatalf("a repeated marker changed the index: %v", again)
	}
	if other := heads(t, store, testReviewOwner, 8); len(other) != 1 {
		t.Fatalf("another pull request's heads: %v", other)
	}
	if foreign := heads(t, store, "user:bob", 7); len(foreign) != 0 {
		t.Fatalf("another owner reads these heads: %v", foreign)
	}
	if _, err := collectReviewErr(store.PRHeads(t.Context(), "", testReviewBot, testReviewRepo, 7)); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("empty owner: %v", err)
	}
	if _, err := collectReviewErr(store.PRHeads(t.Context(), testReviewOwner, testReviewBot, testReviewRepo, 0)); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("pull request 0: %v", err)
	}
}

func collectReviewErr[T any](seq func(func(T, error) bool)) ([]T, error) {
	var out []T
	for rec, err := range seq {
		if err != nil {
			return out, err
		}
		out = append(out, rec)
	}
	return out, nil
}

func TestReviewHeadIndexIgnoresEverythingButAWellFormedMarker(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 14)
	key := nthHead(7, 1)
	if _, err := store.PutReceipt(t.Context(), testReceipt(key, "s1", pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE)); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*pb.ReviewReceipt){
		"unsorted planned slices": func(r *pb.ReviewReceipt) { r.CoveredPaths = []string{"b", "a"} },
		"repeated planned slices": func(r *pb.ReviewReceipt) { r.CoveredPaths = []string{"a", "a"} },
		"no planned slices":       func(r *pb.ReviewReceipt) { r.CoveredPaths = nil },
		"marker in its own plan":  func(r *pb.ReviewReceipt) { r.CoveredPaths = []string{"a", reviewHeadCompleteSlice} },
		"partial":                 func(r *pb.ReviewReceipt) { r.Status = pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL },
		"uncertain":               func(r *pb.ReviewReceipt) { r.Status = pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_UNCERTAIN },
		"recheck of another head": func(r *pb.ReviewReceipt) { r.RecheckHeadSha = strings.Repeat("e", 40) },
		"missing paths":           func(r *pb.ReviewReceipt) { r.MissingPaths = []string{"x"} },
	} {
		k := nthHead(9, len(name))
		r := historyMarker(k, testReviewTime)
		mutate(r)
		_, _ = store.PutReceipt(t.Context(), r)
		if got := heads(t, store, testReviewOwner, 9); len(got) != 0 {
			t.Fatalf("%s indexed: %v", name, got)
		}
	}
	if got := heads(t, store, testReviewOwner, 7); len(got) != 0 {
		t.Fatalf("a slice receipt indexed: %v", got)
	}
}

func TestReviewHeadIndexPrunesOldestFirstInTheSameApply(t *testing.T) {
	t.Parallel()
	svc, store := newReviewStack(t, 14)
	const extra = 5
	for i := range MaxReviewHeadsPerPR + extra {
		putHistoryMarker(t, store, nthHead(7, i), testReviewTime.Add(time.Duration(i)*time.Minute))
	}
	putHistoryMarker(t, store, nthHead(8, 1), testReviewTime)
	got := heads(t, store, testReviewOwner, 7)
	if len(got) != MaxReviewHeadsPerPR {
		t.Fatalf("kept %d heads, want %d", len(got), MaxReviewHeadsPerPR)
	}
	if want := nthHead(7, MaxReviewHeadsPerPR+extra-1).HeadSHA; got[0].HeadSha != want {
		t.Fatalf("newest head %s, want %s", got[0].HeadSha, want)
	}
	if want := nthHead(7, extra).HeadSHA; got[len(got)-1].HeadSha != want {
		t.Fatalf("oldest kept head %s, want %s", got[len(got)-1].HeadSha, want)
	}
	if other := heads(t, store, testReviewOwner, 8); len(other) != 1 {
		t.Fatalf("pruning reached another pull request: %v", other)
	}
	var total int
	if err := svc.store.ForEach(BucketReviewPRHeads, func(string, []byte) error { total++; return nil }); err != nil || total != MaxReviewHeadsPerPR+1 {
		t.Fatalf("bucket holds %d entries, %v", total, err)
	}
	// A completion older than every kept head does not displace one.
	putHistoryMarker(t, store, nthHead(7, 900), testReviewTime.Add(-time.Hour))
	if again := heads(t, store, testReviewOwner, 7); len(again) != MaxReviewHeadsPerPR || again[0].HeadSha != got[0].HeadSha {
		t.Fatalf("an old head displaced a newer one: %d", len(again))
	}
}

func TestReviewModeHistoryRecordsEachModeChange(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 14)
	created, err := store.SaveResponsibility(t.Context(), testResponsibility("r1"))
	if err != nil {
		t.Fatal(err)
	}
	if got := modes(t, store, "r1"); len(got) != 0 {
		t.Fatalf("a create recorded a mode change: %v", got)
	}
	edited := proto.Clone(created).(*pb.ReviewResponsibility)
	edited.QuietPeriod = nil
	edited, err = store.SaveResponsibility(t.Context(), edited)
	if err != nil {
		t.Fatal(err)
	}
	if got := modes(t, store, "r1"); len(got) != 0 {
		t.Fatalf("an edit recorded a mode change: %v", got)
	}
	cutover := switchMode(t, store, edited, pb.ReviewMode_REVIEW_MODE_ACTIVE, testReviewTime)
	rollback := switchMode(t, store, cutover, pb.ReviewMode_REVIEW_MODE_SHADOW, testReviewTime.Add(time.Hour))
	got := modes(t, store, "r1")
	if len(got) != 2 {
		t.Fatalf("history %v", got)
	}
	c := got[1]
	if c.Sequence != 1 || c.From != pb.ReviewMode_REVIEW_MODE_SHADOW || c.To != pb.ReviewMode_REVIEW_MODE_ACTIVE || c.Actor != testReviewOwner || c.Revision != cutover.Revision ||
		!c.At.AsTime().Equal(testReviewTime) || c.Reason != "because REVIEW_MODE_ACTIVE" || c.Owner != testReviewOwner || c.BotId != testReviewBot || c.ResponsibilityId != "r1" {
		t.Fatalf("cutover entry %v", c)
	}
	if r := got[0]; r.Sequence != 2 || r.From != pb.ReviewMode_REVIEW_MODE_ACTIVE || r.To != pb.ReviewMode_REVIEW_MODE_SHADOW || r.Revision != rollback.Revision {
		t.Fatalf("rollback entry %v", r)
	}
	if _, err := collectReviewErr(store.ModeHistory(t.Context(), "user:bob", testReviewBot, "r1")); !errors.Is(err, ErrReviewNotFound) {
		t.Fatalf("another owner reads the history: %v", err)
	}
	if _, err := collectReviewErr(store.ModeHistory(t.Context(), testReviewOwner, "other-bot", "r1")); !errors.Is(err, ErrReviewNotFound) {
		t.Fatalf("another bot reads the history: %v", err)
	}
}

func TestReviewModeChangeWithoutAnActorOrTimeIsRefusedAtContract14(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 14)
	created, err := store.SaveResponsibility(t.Context(), testResponsibility("r1"))
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*pb.ReviewResponsibility){
		"no actor": func(r *pb.ReviewResponsibility) { r.ModeChangedAt = timestamppb.New(testReviewTime) },
		"no time":  func(r *pb.ReviewResponsibility) { r.ModeChangedBy = testReviewOwner },
	} {
		next := proto.Clone(created).(*pb.ReviewResponsibility)
		next.Mode = pb.ReviewMode_REVIEW_MODE_ACTIVE
		mutate(next)
		if _, err := store.SaveResponsibility(t.Context(), next); !errors.Is(err, ErrReviewInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	got, err := store.GetResponsibility(t.Context(), testReviewOwner, testReviewBot, "r1")
	if err != nil || got.Mode != pb.ReviewMode_REVIEW_MODE_SHADOW || got.Revision != created.Revision {
		t.Fatalf("a refused change was applied: %v %v", got, err)
	}
}

func TestReviewModeHistoryPrunesOldestFirstAndKeepsCounting(t *testing.T) {
	t.Parallel()
	svc, store := newReviewStack(t, 14)
	rec, err := store.SaveResponsibility(t.Context(), testResponsibility("r1"))
	if err != nil {
		t.Fatal(err)
	}
	const extra = 7
	total := MaxReviewModeHistory + extra
	for i := range total {
		to := pb.ReviewMode_REVIEW_MODE_ACTIVE
		if i%2 == 1 {
			to = pb.ReviewMode_REVIEW_MODE_SHADOW
		}
		rec = switchMode(t, store, rec, to, testReviewTime.Add(time.Duration(i)*time.Minute))
	}
	got := modes(t, store, "r1")
	if len(got) != MaxReviewModeHistory {
		t.Fatalf("kept %d changes, want %d", len(got), MaxReviewModeHistory)
	}
	if got[0].Sequence != uint64(total) || got[len(got)-1].Sequence != uint64(extra+1) {
		t.Fatalf("kept sequences %d down to %d", got[0].Sequence, got[len(got)-1].Sequence)
	}
	if n := storedKeys(t, svc, BucketReviewModeHistory, reviewModePrefix("r1")); n != MaxReviewModeHistory {
		t.Fatalf("the bucket holds %d changes, want %d", n, MaxReviewModeHistory)
	}
	other := testResponsibility("r2")
	other.Owner = testReviewOtherOwner
	saved, err := store.SaveResponsibility(t.Context(), other)
	if err != nil {
		t.Fatal(err)
	}
	next := proto.Clone(saved).(*pb.ReviewResponsibility)
	next.Mode, next.ModeChangedBy, next.ModeChangedAt = pb.ReviewMode_REVIEW_MODE_ACTIVE, testReviewOtherOwner, timestamppb.New(testReviewTime)
	if _, err := store.SaveResponsibility(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	if again := modes(t, store, "r1"); len(again) != MaxReviewModeHistory {
		t.Fatalf("another responsibility's change pruned this one: %d", len(again))
	}
}

func TestReviewModeHistoryIsDeletedWithItsResponsibility(t *testing.T) {
	t.Parallel()
	svc, store := newReviewStack(t, 14)
	rec := activeResponsibility(t, store, "r1")
	keep := activeResponsibility(t, store, "r10")
	if len(modes(t, store, "r1")) != 1 {
		t.Fatal("no history to delete")
	}
	if err := store.DeleteResponsibility(t.Context(), testReviewOwner, testReviewBot, rec.Id, rec.Revision); err != nil {
		t.Fatal(err)
	}
	var left []string
	if err := svc.store.ForEach(BucketReviewModeHistory, func(k string, _ []byte) error { left = append(left, k); return nil }); err != nil {
		t.Fatal(err)
	}
	if want := []string{reviewModeKey(keep.Id, 1)}; !slices.Equal(left, want) {
		t.Fatalf("history left after retirement: %v, want %v", left, want)
	}
}

func TestReviewPostIntentIsCreateIfAbsentAndPostedOnce(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 14)
	rec := activeResponsibility(t, store, "r1")
	intent := historyIntent(rec, 0)
	created, err := store.PutPostIntent(t.Context(), intent)
	if err != nil {
		t.Fatal(err)
	}
	if created.State != pb.ReviewPostState_REVIEW_POST_STATE_PENDING || created.Revision != 1 || created.GithubReviewId != 0 || created.PostedAt != nil || created.ResponsibilityRevision != rec.Revision {
		t.Fatalf("created %v", created)
	}
	key := ReviewPostKeyOf(intent)
	// A second create, even from a later clock and with a different creation time, returns the first intent unchanged.
	later := proto.Clone(intent).(*pb.ReviewPostIntent)
	later.CreatedAt = timestamppb.New(testReviewTime.Add(time.Hour))
	again, err := store.PutPostIntent(t.Context(), later)
	if err != nil || !proto.Equal(again, created) {
		t.Fatalf("second create: %v %v", again, err)
	}
	if other, err := store.PutPostIntent(t.Context(), historyIntent(rec, 1)); err != nil || other.Round != 1 || reviewPostID(other) == reviewPostID(created) {
		t.Fatalf("another round shares the intent: %v %v", other, err)
	}

	posted, err := store.MarkPosted(t.Context(), testReviewOwner, testReviewBot, key, 4242)
	if err != nil {
		t.Fatal(err)
	}
	if posted.State != pb.ReviewPostState_REVIEW_POST_STATE_POSTED || posted.GithubReviewId != 4242 || posted.Revision != 2 || !posted.PostedAt.AsTime().Equal(testReviewTime) {
		t.Fatalf("posted %v", posted)
	}
	if same, err := store.MarkPosted(t.Context(), testReviewOwner, testReviewBot, key, 4242); err != nil || !proto.Equal(same, posted) {
		t.Fatalf("repeat with the same review: %v %v", same, err)
	}
	if _, err := store.MarkPosted(t.Context(), testReviewOwner, testReviewBot, key, 9999); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("a second review recorded: %v", err)
	}
	if kept, err := store.PutPostIntent(t.Context(), intent); err != nil || kept.State != pb.ReviewPostState_REVIEW_POST_STATE_POSTED || kept.GithubReviewId != 4242 {
		t.Fatalf("a create over a posted intent: %v %v", kept, err)
	}
	if _, err := store.PostIntent(t.Context(), testReviewOtherOwner, testReviewBot, key); !errors.Is(err, ErrReviewNotFound) {
		t.Fatalf("another owner reads the intent: %v", err)
	}
	wrong := key
	wrong.HeadSHA = strings.Repeat("c", 40)
	if _, err := store.PostIntent(t.Context(), testReviewOwner, testReviewBot, wrong); !errors.Is(err, ErrReviewNotFound) {
		t.Fatalf("another head: %v", err)
	}
	if _, err := store.MarkPosted(t.Context(), testReviewOwner, testReviewBot, wrong, 1); !errors.Is(err, ErrReviewNotFound) {
		t.Fatalf("mark of an absent intent: %v", err)
	}
}

func TestReviewPostIntentNeedsALiveActiveResponsibilityAtItsRevision(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 14)
	shadow, err := store.SaveResponsibility(t.Context(), testResponsibility("r1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutPostIntent(t.Context(), historyIntent(shadow, 0)); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("intent for a shadow responsibility: %v", err)
	}
	rec := switchMode(t, store, shadow, pb.ReviewMode_REVIEW_MODE_ACTIVE, testReviewTime)
	stale := historyIntent(rec, 0)
	stale.ResponsibilityRevision = shadow.Revision
	if _, err := store.PutPostIntent(t.Context(), stale); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("intent at a stale revision: %v", err)
	}
	foreign := historyIntent(rec, 0)
	foreign.Owner = testReviewOtherOwner
	if _, err := store.PutPostIntent(t.Context(), foreign); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("intent for another owner's responsibility: %v", err)
	}
	missing := historyIntent(rec, 0)
	missing.ResponsibilityId = "absent"
	if _, err := store.PutPostIntent(t.Context(), missing); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("intent for a missing responsibility: %v", err)
	}
	intent, err := store.PutPostIntent(t.Context(), historyIntent(rec, 0))
	if err != nil {
		t.Fatal(err)
	}
	// Rollback stops new intents but the recorded post is still accepted afterwards.
	rolledBack := switchMode(t, store, rec, pb.ReviewMode_REVIEW_MODE_SHADOW, testReviewTime.Add(time.Hour))
	if _, err := store.PutPostIntent(t.Context(), historyIntent(rolledBack, 5)); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("intent after rollback: %v", err)
	}
	if posted, err := store.MarkPosted(t.Context(), testReviewOwner, testReviewBot, ReviewPostKeyOf(intent), 77); err != nil || posted.GithubReviewId != 77 {
		t.Fatalf("mark after rollback: %v %v", posted, err)
	}
}

func TestReviewPostIntentFSMRejectsForgedEntries(t *testing.T) {
	t.Parallel()
	svc, store := newReviewStack(t, 14)
	rec := activeResponsibility(t, store, "r1")
	intent, err := store.PutPostIntent(t.Context(), historyIntent(rec, 0))
	if err != nil {
		t.Fatal(err)
	}
	id := reviewPostID(intent)
	posted := func(mutate func(*pb.ReviewPostIntent)) *pb.ReviewPostIntent {
		p := proto.Clone(intent).(*pb.ReviewPostIntent)
		p.State, p.GithubReviewId, p.PostedAt = pb.ReviewPostState_REVIEW_POST_STATE_POSTED, 5, timestamppb.New(testReviewTime)
		mutate(p)
		return p
	}
	one, two := uint64(1), uint64(2)
	claim := func(expected *uint64, p *pb.ReviewPostIntent) *pb.LogEntry {
		return &pb.LogEntry{Op: pb.LogOp_LOG_OP_CLAIM, Id: id, ExpectedRevision: expected, Payload: &pb.LogEntry_ReviewPostIntent{ReviewPostIntent: p}}
	}
	fresh := historyIntent(rec, 3)
	freshID := reviewPostID(fresh)
	put := func(p *pb.ReviewPostIntent, entryID string) *pb.LogEntry {
		return &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: entryID, Payload: &pb.LogEntry_ReviewPostIntent{ReviewPostIntent: p}}
	}
	withState := func(mutate func(*pb.ReviewPostIntent)) *pb.ReviewPostIntent {
		p := proto.Clone(fresh).(*pb.ReviewPostIntent)
		mutate(p)
		return p
	}
	cases := map[string]*pb.LogEntry{
		"claim without a revision":  claim(nil, posted(func(*pb.ReviewPostIntent) {})),
		"claim at a stale revision": claim(&two, posted(func(*pb.ReviewPostIntent) {})),
		"claim to pending":          claim(&one, func() *pb.ReviewPostIntent { p := proto.Clone(intent).(*pb.ReviewPostIntent); p.Revision = 2; return p }()),
		"claim with no review id":   claim(&one, posted(func(p *pb.ReviewPostIntent) { p.GithubReviewId = 0 })),
		"claim with no post time":   claim(&one, posted(func(p *pb.ReviewPostIntent) { p.PostedAt = nil })),
		"claim by another owner":    claim(&one, posted(func(p *pb.ReviewPostIntent) { p.Owner = testReviewOtherOwner })),
		"claim of another record":   claim(&one, posted(func(p *pb.ReviewPostIntent) { p.ResponsibilityRevision++ })),
		"claim of an absent intent": {Op: pb.LogOp_LOG_OP_CLAIM, Id: freshID, ExpectedRevision: &one, Payload: &pb.LogEntry_ReviewPostIntent{ReviewPostIntent: posted(func(p *pb.ReviewPostIntent) { p.Round = 3 })}},
		"claim under another id":    {Op: pb.LogOp_LOG_OP_CLAIM, Id: freshID, ExpectedRevision: &one, Payload: &pb.LogEntry_ReviewPostIntent{ReviewPostIntent: posted(func(*pb.ReviewPostIntent) {})}},
		"delete":                    {Op: pb.LogOp_LOG_OP_DELETE, Id: id, Payload: &pb.LogEntry_ReviewPostIntent{ReviewPostIntent: intent}},
		"put under another id":      put(fresh, "forged"),
		"put already posted": put(withState(func(p *pb.ReviewPostIntent) {
			p.State, p.GithubReviewId, p.PostedAt = pb.ReviewPostState_REVIEW_POST_STATE_POSTED, 5, timestamppb.New(testReviewTime)
		}), freshID),
		"put with a revision":         put(withState(func(p *pb.ReviewPostIntent) { p.Revision = 9 }), freshID),
		"put with no responsibility":  put(withState(func(p *pb.ReviewPostIntent) { p.ResponsibilityId = "" }), freshID),
		"put with a round over bound": put(withState(func(p *pb.ReviewPostIntent) { p.Round = MaxReviewRounds + 1 }), freshID),
		"put with a short head":       put(withState(func(p *pb.ReviewPostIntent) { p.HeadSha = "abc" }), freshID),
	}
	for name, entry := range cases {
		if err := svc.applyEntry(t.Context(), entry); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := svc.store.Get(BucketReviewPosts, "forged"); !IsNotFound(err) {
		t.Fatalf("a forged intent was stored: %v", err)
	}
	got, err := store.PostIntent(t.Context(), testReviewOwner, testReviewBot, ReviewPostKeyOf(intent))
	if err != nil || !proto.Equal(got, intent) {
		t.Fatalf("the intent changed under forged entries: %v %v", got, err)
	}
}

func TestReviewActivationBackfillsHeadsAndSeedsModeHistory(t *testing.T) {
	t.Parallel()
	svc, store := newReviewStack(t, 13)
	for i := range 3 {
		putHistoryMarker(t, store, nthHead(7, i), testReviewTime.Add(time.Duration(i)*time.Minute))
	}
	const overflow = 4
	for i := range MaxReviewHeadsPerPR + overflow {
		putHistoryMarker(t, store, nthHead(8, i), testReviewTime.Add(time.Duration(i)*time.Minute))
	}
	putHistoryMarker(t, store, nthHead(9, 1), testReviewTime)
	if _, err := store.PutReceipt(t.Context(), testReceipt(nthHead(10, 1), "s1", pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE)); err != nil {
		t.Fatal(err)
	}
	malformed := historyMarker(nthHead(11, 1), testReviewTime)
	malformed.CoveredPaths = []string{"b", "a"}
	if _, err := store.PutReceipt(t.Context(), malformed); err != nil {
		t.Fatal(err)
	}
	cutover := activeResponsibility(t, store, "r1")
	if _, err := store.SaveResponsibility(t.Context(), testResponsibility("r2")); err != nil {
		t.Fatal(err)
	}
	gone := activeResponsibility(t, store, "gone")
	if err := store.DeleteResponsibility(t.Context(), testReviewOwner, testReviewBot, gone.Id, gone.Revision); err != nil {
		t.Fatal(err)
	}

	activateProvenanceContract(t, svc, 14)

	if got := heads(t, store, testReviewOwner, 7); len(got) != 3 || got[0].HeadSha != nthHead(7, 2).HeadSHA {
		t.Fatalf("backfilled heads of PR 7: %v", got)
	}
	capped := heads(t, store, testReviewOwner, 8)
	if n := storedKeys(t, svc, BucketReviewPRHeads, reviewHeadPrefix(testReviewOwner, testReviewBot, testReviewRepo, 8)); n != MaxReviewHeadsPerPR {
		t.Fatalf("backfill stored %d heads of PR 8, want %d", n, MaxReviewHeadsPerPR)
	}
	if len(capped) != MaxReviewHeadsPerPR || capped[0].HeadSha != nthHead(8, MaxReviewHeadsPerPR+overflow-1).HeadSHA || capped[len(capped)-1].HeadSha != nthHead(8, overflow).HeadSHA {
		t.Fatalf("backfill did not keep the newest %d heads of PR 8: %d", MaxReviewHeadsPerPR, len(capped))
	}
	for pr, want := range map[uint64]int{9: 1, 10: 0, 11: 0} {
		if got := heads(t, store, testReviewOwner, pr); len(got) != want {
			t.Fatalf("PR %d backfilled %d heads, want %d", pr, len(got), want)
		}
	}
	seeded := modes(t, store, "r1")
	if len(seeded) != 1 || seeded[0].Sequence != 1 || seeded[0].From != pb.ReviewMode_REVIEW_MODE_SHADOW || seeded[0].To != pb.ReviewMode_REVIEW_MODE_ACTIVE ||
		seeded[0].Actor != testReviewOwner || seeded[0].Revision != cutover.Revision || !seeded[0].At.AsTime().Equal(testReviewTime) {
		t.Fatalf("seeded history %v", seeded)
	}
	if got := modes(t, store, "r2"); len(got) != 0 {
		t.Fatalf("a responsibility with no recorded change was seeded: %v", got)
	}
	if _, err := svc.store.Get(BucketReviewModeHistory, reviewModeKey("gone", 1)); !IsNotFound(err) {
		t.Fatalf("a retired responsibility was seeded: %v", err)
	}
	if rolledBack := switchMode(t, store, cutover, pb.ReviewMode_REVIEW_MODE_SHADOW, testReviewTime.Add(time.Hour)); len(modes(t, store, "r1")) != 2 || modes(t, store, "r1")[0].Sequence != 2 || rolledBack.Mode != pb.ReviewMode_REVIEW_MODE_SHADOW {
		t.Fatal("a later change did not continue the seeded sequence")
	}
}

func TestReviewActivationBackfillIsCountedAndIdempotent(t *testing.T) {
	t.Parallel()
	svc, store := newReviewStack(t, 13)
	for i := range 5 {
		putHistoryMarker(t, store, nthHead(7, i), testReviewTime.Add(time.Duration(i)*time.Minute))
	}
	for i := range MaxReviewHeadsPerPR + 3 {
		putHistoryMarker(t, store, nthHead(8, i), testReviewTime.Add(time.Duration(i)*time.Minute))
	}
	activeResponsibility(t, store, "r1")
	activeResponsibility(t, store, "r2")
	var backfilled, seeded int
	err := svc.store.loadDB().Update(func(tx *bolt.Tx) error {
		for _, name := range reviewHistoryBuckets {
			if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
				return err
			}
		}
		var err error
		if backfilled, err = backfillReviewHeads(tx, svc.store.cipher); err != nil {
			return err
		}
		seeded, err = seedReviewModeHistory(tx, svc.store.cipher)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if backfilled != 5+MaxReviewHeadsPerPR || seeded != 2 {
		t.Fatalf("counted %d heads and %d seeded changes", backfilled, seeded)
	}
	before := map[string][]byte{}
	if err := svc.store.ForEach(BucketReviewPRHeads, func(k string, v []byte) error { before[k] = bytes.Clone(v); return nil }); err != nil {
		t.Fatal(err)
	}
	err = svc.store.loadDB().Update(func(tx *bolt.Tx) error {
		n, err := backfillReviewHeads(tx, svc.store.cipher)
		if n != backfilled {
			t.Errorf("a second backfill counted %d, want %d", n, backfilled)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	after := map[string][]byte{}
	if err := svc.store.ForEach(BucketReviewPRHeads, func(k string, v []byte) error { after[k] = bytes.Clone(v); return nil }); err != nil {
		t.Fatal(err)
	}
	if !maps.EqualFunc(before, after, bytes.Equal) {
		t.Fatal("a second backfill changed the index")
	}
}

func TestReviewHistoryStateValidation(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 13)
	db := svc.store.loadDB()
	validate := func() error {
		return db.View(func(tx *bolt.Tx) error { _, err := validateStateFormat(tx, svc.store.cipher, true); return err })
	}
	if err := db.Update(func(tx *bolt.Tx) error { _, err := tx.CreateBucket([]byte(BucketReviewPosts)); return err }); err != nil {
		t.Fatal(err)
	}
	if err := validate(); err == nil || !strings.Contains(err.Error(), "contract below 14") {
		t.Fatalf("a history bucket below 14 validated: %v", err)
	}
	if err := db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte(BucketReviewPosts)) }); err != nil {
		t.Fatal(err)
	}
	activateProvenanceContract(t, svc, 14)
	if err := validate(); err != nil {
		t.Fatalf("empty history at 14: %v", err)
	}

	marker := historyMarker(nthHead(7, 1), testReviewTime)
	head := reviewHeadEntryOf(marker)
	headRaw, _ := proto.Marshal(head)
	change := &pb.ReviewModeChange{ResponsibilityId: "r1", Owner: testReviewOwner, BotId: testReviewBot, From: pb.ReviewMode_REVIEW_MODE_SHADOW, To: pb.ReviewMode_REVIEW_MODE_ACTIVE, Actor: testReviewOwner, At: timestamppb.New(testReviewTime), Revision: 2, Sequence: 1}
	changeRaw, _ := proto.Marshal(change)
	intent := historyIntent(testResponsibility("r1"), 0)
	intent.ResponsibilityRevision, intent.Revision = 2, 1
	intentRaw, _ := proto.Marshal(intent)
	for _, good := range []struct {
		bucket, key string
		raw         []byte
	}{
		{BucketReviewPRHeads, reviewHeadKey(head), headRaw},
		{BucketReviewModeHistory, reviewModeKey("r1", 1), changeRaw},
		{BucketReviewPosts, reviewPostID(intent), intentRaw},
	} {
		if err := svc.store.Put(good.bucket, good.key, good.raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := validate(); err != nil {
		t.Fatalf("well-formed history: %v", err)
	}
	badChange := proto.Clone(change).(*pb.ReviewModeChange)
	badChange.To = badChange.From
	badChangeRaw, _ := proto.Marshal(badChange)
	pending := proto.Clone(intent).(*pb.ReviewPostIntent)
	pending.GithubReviewId = 9
	pendingRaw, _ := proto.Marshal(pending)
	for name, bad := range map[string]struct {
		bucket, key string
		raw         []byte
		want        string
	}{
		"head under a wrong key":        {BucketReviewPRHeads, strings.Replace(reviewHeadKey(head), "/0", "/1", 1), headRaw, "under its key"},
		"head with a short key":         {BucketReviewPRHeads, "short", headRaw, "invalid review_pr_heads key"},
		"head that is not a head":       {BucketReviewPRHeads, reviewHeadKey(head), []byte{0xff, 0xff}, "invalid review_pr_heads record"},
		"mode change to the same mode":  {BucketReviewModeHistory, reviewModeKey("r1", 1), badChangeRaw, "shadow and active"},
		"mode change under a bad key":   {BucketReviewModeHistory, "r1/seven", changeRaw, "invalid review_mode_history key"},
		"mode change under another seq": {BucketReviewModeHistory, reviewModeKey("r1", 2), changeRaw, "under its key"},
		"intent under a wrong id":       {BucketReviewPosts, strings.Repeat("a", 64), intentRaw, "under its key"},
		"intent with a short id":        {BucketReviewPosts, "abc", intentRaw, "invalid review_posts key"},
		"pending intent with a review":  {BucketReviewPosts, reviewPostID(intent), pendingRaw, "pending post intent"},
	} {
		if err := svc.store.Put(bad.bucket, bad.key, bad.raw); err != nil {
			t.Fatal(err)
		}
		if err := validate(); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%s validated: %v", name, err)
		}
		if err := svc.store.Delete(bad.bucket, bad.key); err != nil {
			t.Fatal(err)
		}
		if bad.key == reviewHeadKey(head) || bad.key == reviewPostID(intent) || bad.key == reviewModeKey("r1", 1) {
			if err := svc.store.Put(bad.bucket, bad.key, map[string][]byte{BucketReviewPRHeads: headRaw, BucketReviewModeHistory: changeRaw, BucketReviewPosts: intentRaw}[bad.bucket]); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := validate(); err != nil {
		t.Fatalf("state after the refusals: %v", err)
	}
}

func TestReviewHistoryBucketsAreNeverArchived(t *testing.T) {
	t.Parallel()
	excluded := slices.Concat(reviewBuckets, reviewRetirementBuckets, reviewHistoryBuckets, []string{bucketReviewInboxAdmissions})
	for _, kind := range archiveKinds {
		if slices.Contains(excluded, kind.bucket) {
			t.Fatalf("archive kind %q exports review bucket %q", kind.kind, kind.bucket)
		}
	}
	for _, bucket := range reviewHistoryBuckets {
		if !slices.Contains(allBuckets, bucket) {
			t.Fatalf("%s is not a recognised state bucket", bucket)
		}
	}
}

func TestReviewHistoryKeysAreFixedShape(t *testing.T) {
	t.Parallel()
	head := reviewHeadEntryOf(historyMarker(nthHead(7, 1), testReviewTime))
	for bucket, key := range map[string]string{
		BucketReviewPRHeads:     reviewHeadKey(head),
		BucketReviewModeHistory: reviewModeKey("r1", 42),
		BucketReviewPosts:       ReviewPostKey{ResponsibilityID: "r1", Repository: testReviewRepo, PRNumber: 7, HeadSHA: testReviewHead, BaseSHA: testReviewBase, ProfileVersion: "1.0.0"}.ID(),
	} {
		if !validReviewHistoryKey(bucket, []byte(key)) {
			t.Errorf("%s key %q is not a valid shape", bucket, key)
		}
	}
	a := ReviewPostKey{ResponsibilityID: "r1", Repository: testReviewRepo, PRNumber: 7, HeadSHA: testReviewHead, BaseSHA: testReviewBase, ProfileVersion: "1.0.0"}
	b := a
	b.Round = 1
	c := a
	c.ResponsibilityID, c.Repository = "r", "1"+testReviewRepo
	if a.ID() == b.ID() || a.ID() == c.ID() {
		t.Fatal("distinct post keys share an ID")
	}
}

// newHistoryVoters starts three voters at contract 13 with one leader and both followers added.
func newHistoryVoters(t *testing.T) reviewVoters {
	t.Helper()
	voters := reviewVoters{{id: "a"}, {id: "b"}, {id: "c"}}
	for _, v := range voters {
		v.dir = t.TempDir()
		var err error
		if v.key, err = crypto.GenerateKey(); err != nil {
			t.Fatal(err)
		}
	}
	voters.start(t, true)
	t.Cleanup(func() {
		for _, v := range voters {
			if v.node != nil {
				v.stop()
			}
		}
	})
	waitTestRaftLeader(t, voters[0].node)
	for _, v := range voters[1:] {
		if err := voters[0].node.AddVoter(raft.ServerID(v.id), raft.ServerAddress(v.id)); err != nil {
			t.Fatal(err)
		}
	}
	waitTestRaftLeader(t, voters[0].node)
	for _, v := range voters {
		activateDirect(t, v.store, contractReviewAdmissions)
	}
	return voters
}

type historyCell struct{ bucket, key string }

// historyCells are the stored cells the voters must agree on: five heads, three mode changes and two intents.
func historyCells(t *testing.T, store *ReviewStateStore, posted, pending *pb.ReviewPostIntent) []historyCell {
	t.Helper()
	var cells []historyCell
	for _, h := range heads(t, store, testReviewOwner, 7) {
		cells = append(cells, historyCell{BucketReviewPRHeads, reviewHeadKey(h)})
	}
	for seq := uint64(1); seq <= 3; seq++ {
		cells = append(cells, historyCell{BucketReviewModeHistory, reviewModeKey("r1", seq)})
	}
	cells = append(cells, historyCell{BucketReviewPosts, reviewPostID(posted)}, historyCell{BucketReviewPosts, reviewPostID(pending)})
	if len(cells) != 5+3+2 {
		t.Fatalf("expected 5 heads, 3 mode changes and 2 intents, have %d cells", len(cells))
	}
	return cells
}

// restoreHistorySnapshot restores a physical snapshot of v into a fresh store.
func restoreHistorySnapshot(t *testing.T, v *reviewVoter) *Store {
	t.Helper()
	var image bytes.Buffer
	if err := v.store.WriteSnapshot(&image); err != nil {
		t.Fatal(err)
	}
	restored, err := OpenStore(filepath.Join(t.TempDir(), "restored.db"), v.key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	if err := restored.RestoreFromSnapshot(&image); err != nil {
		t.Fatal(err)
	}
	return restored
}

// continueModeSequence applies a mode change on a restored store and checks the history sequence carries on.
func continueModeSequence(t *testing.T, restored *Store, reactivated *pb.ReviewResponsibility) {
	t.Helper()
	next := proto.Clone(reactivated).(*pb.ReviewResponsibility)
	next.Mode, next.ModeChangedBy, next.ModeChangedAt = pb.ReviewMode_REVIEW_MODE_SHADOW, testReviewOwner, timestamppb.New(testReviewTime.Add(3*time.Hour))
	raw, err := proto.Marshal(responsibilityEntry(pb.LogOp_LOG_OP_CLAIM, next, reactivated.Revision))
	if err != nil {
		t.Fatal(err)
	}
	if err, _ := NewFSM(restored).Apply(&raft.Log{Data: raw}).(error); err != nil {
		t.Fatalf("mode change on the restored store: %v", err)
	}
	if _, err := restored.Get(BucketReviewModeHistory, reviewModeKey("r1", 4)); err != nil {
		t.Fatalf("the restored store did not continue the sequence: %v", err)
	}
}

func TestReviewHistoryIsIdenticalAcrossVoters(t *testing.T) {
	voters := newHistoryVoters(t)

	// History written under 13 is backfilled and seeded when every voter activates 14.
	first := voters[0].reviews
	first.now = func() time.Time { return testReviewTime }
	for i := range 4 {
		putHistoryMarker(t, first, nthHead(7, i), testReviewTime.Add(time.Duration(i)*time.Minute))
	}
	cutover := activeResponsibility(t, first, "r1")
	voters.waitConverged(t, voters...)
	for _, v := range voters {
		if got := collectReview(t, v.reviews.PRHeads(t.Context(), testReviewOwner, testReviewBot, testReviewRepo, 7)); len(got) != 0 {
			t.Fatalf("%s indexed heads below 14", v.id)
		}
		activateDirect(t, v.store, contractReviewHistory)
	}

	leader := voters.leader(t)
	putHistoryMarker(t, leader.reviews, nthHead(7, 4), testReviewTime.Add(4*time.Minute))
	rolledBack := switchMode(t, leader.reviews, cutover, pb.ReviewMode_REVIEW_MODE_SHADOW, testReviewTime.Add(time.Hour))
	reactivated := switchMode(t, leader.reviews, rolledBack, pb.ReviewMode_REVIEW_MODE_ACTIVE, testReviewTime.Add(2*time.Hour))
	intent, err := leader.reviews.PutPostIntent(t.Context(), historyIntent(reactivated, 0))
	if err != nil {
		t.Fatal(err)
	}
	posted, err := leader.reviews.MarkPosted(t.Context(), testReviewOwner, testReviewBot, ReviewPostKeyOf(intent), 31337)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := leader.reviews.PutPostIntent(t.Context(), historyIntent(reactivated, 1))
	if err != nil {
		t.Fatal(err)
	}
	voters.waitConverged(t, voters...)

	cells := historyCells(t, leader.reviews, posted, pending)
	want := map[historyCell][]byte{}
	for _, c := range cells {
		want[c] = reviewRaw(t, leader, c.bucket, c.key)
	}
	assertSame := func(stage string, live ...*reviewVoter) {
		t.Helper()
		for _, v := range live {
			for _, c := range cells {
				if got := reviewRaw(t, v, c.bucket, c.key); !bytes.Equal(got, want[c]) {
					t.Fatalf("%s: %s %s/%s differs", stage, v.id, c.bucket, c.key)
				}
			}
		}
	}
	assertSame("replicated", voters...)

	transferControlLeader(t, voters[0].node, voters[1].node)
	voters[0].stop()
	voters[0].node = nil
	live := voters[1:]
	if got, err := live.leader(t).reviews.PutPostIntent(t.Context(), historyIntent(reactivated, 0)); err != nil || !proto.Equal(got, posted) {
		t.Fatalf("create of a posted intent after failover: %v %v", got, err)
	}
	live.waitConverged(t, live...)
	assertSame("after leader loss", live...)

	for _, v := range live {
		if err := v.node.Raft.Snapshot().Error(); err != nil {
			t.Fatal(err)
		}
		v.stop()
		v.node = nil
	}
	voters.start(t, false)
	restarted := voters.leader(t)
	voters.waitConverged(t, voters...)
	assertSame("after restarting every node", voters...)
	if got := modes(t, restarted.reviews, "r1"); len(got) != 3 || got[0].Sequence != 3 {
		t.Fatalf("mode history after restart: %v", got)
	}

	restored := restoreHistorySnapshot(t, restarted)
	assertSame("restored from snapshot", &reviewVoter{id: "restored", store: restored})
	continueModeSequence(t, restored, reactivated)
}

func BenchmarkReviewHistoryMarkerApply(b *testing.B) {
	key, err := crypto.GenerateKey()
	if err != nil {
		b.Fatal(err)
	}
	open := func(b *testing.B, active uint32) *FSM {
		store, err := OpenStore(filepath.Join(b.TempDir(), "state.db"), key)
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { _ = store.Close() })
		// DECISION: fsync is ~8ms here and hides the apply's own cost, so the benchmark skips it.
		store.loadDB().NoSync = true
		for target := contractReviewState; target <= active; target++ {
			activateDirect(b, store, target)
		}
		return NewFSM(store)
	}
	apply := func(b *testing.B, fsm *FSM, raw []byte) {
		if err, _ := fsm.Apply(&raft.Log{Data: raw}).(error); err != nil {
			b.Fatal(err)
		}
	}
	marker := func(b *testing.B, pr uint64, n int) []byte {
		r := historyMarker(nthHead(pr, n), testReviewTime.Add(time.Duration(n)*time.Second))
		raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: reviewReceiptKey(r), Payload: &pb.LogEntry_ReviewReceipt{ReviewReceipt: r}})
		if err != nil {
			b.Fatal(err)
		}
		return raw
	}
	for _, c := range []struct {
		name   string
		active uint32
		held   int
	}{
		{"below 14", contractReviewAdmissions, 0},
		{"at 14 with no earlier heads", contractReviewHistory, 0},
		{"at 14 with the index full", contractReviewHistory, MaxReviewHeadsPerPR},
	} {
		b.Run(c.name, func(b *testing.B) {
			fsm := open(b, c.active)
			for i := range c.held {
				apply(b, fsm, marker(b, 7, i))
			}
			n := c.held
			for b.Loop() {
				n++
				b.StopTimer()
				raw := marker(b, 7, n)
				b.StartTimer()
				apply(b, fsm, raw)
			}
		})
	}
	b.Run("mode change at 14", func(b *testing.B) {
		fsm := open(b, contractReviewHistory)
		rec := testResponsibility("bench")
		raw, err := proto.Marshal(responsibilityEntry(pb.LogOp_LOG_OP_CLAIM, rec, 0))
		if err != nil {
			b.Fatal(err)
		}
		apply(b, fsm, raw)
		revision := uint64(1)
		for b.Loop() {
			rec = proto.Clone(rec).(*pb.ReviewResponsibility)
			rec.Mode = otherReviewMode(rec.Mode)
			rec.ModeChangedBy, rec.ModeChangedAt = testReviewOwner, timestamppb.New(testReviewTime)
			b.StopTimer()
			raw, err := proto.Marshal(responsibilityEntry(pb.LogOp_LOG_OP_CLAIM, rec, revision))
			if err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
			apply(b, fsm, raw)
			revision++
		}
	})
}

func TestReviewHistoryActiveFollowsTheContract(t *testing.T) {
	var nilStore *ReviewStateStore
	if nilStore.ReviewHistoryActive() {
		t.Fatal("a nil store reported history active")
	}
	for active, want := range map[uint32]bool{contractReviewAdmissions: false, contractReviewHistory: true} {
		_, store := newReviewStack(t, active)
		if store.ReviewHistoryActive() != want {
			t.Fatalf("contract %d: history active = %v, want %v", active, !want, want)
		}
	}
}
