package readiness

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const stackBasePR = 5

// headEntry is an index entry for the fixture's pull request completed ago before the fixture clock.
func headEntry(head string, ago time.Duration, edit ...func(*pb.ReviewHeadEntry)) *pb.ReviewHeadEntry {
	h := &pb.ReviewHeadEntry{Owner: "user:owner", BotId: "flint", Repository: "acme/app", PrNumber: 7, HeadSha: head, BaseSha: baseSHA, ProfileSkill: "pr-review", ProfileVersion: "1.0.2", CompletedAt: timestamppb.New(t0.Add(ago))}
	for _, f := range edit {
		f(h)
	}
	return h
}

func hasRelease(d Decision, r ReleaseReason) bool { return slices.Contains(d.Releases, r) }

func TestDispatcherEarlierHeadsFeedHistory(t *testing.T) {
	cases := []struct {
		name  string
		heads []*pb.ReviewHeadEntry
		err   error
		newer bool
		hold  HoldReason
	}{
		{name: "a completed earlier head releases new_head", heads: []*pb.ReviewHeadEntry{headEntry(headA, -3*time.Hour)}, newer: true},
		{name: "no index entries behaves as a first review"},
		{name: "another profile version is ignored", heads: []*pb.ReviewHeadEntry{headEntry(headA, -3*time.Hour, func(h *pb.ReviewHeadEntry) { h.ProfileVersion = "2.0.0" })}},
		{name: "another profile skill is ignored", heads: []*pb.ReviewHeadEntry{headEntry(headA, -3*time.Hour, func(h *pb.ReviewHeadEntry) { h.ProfileSkill = "other" })}},
		{name: "another owner is ignored", heads: []*pb.ReviewHeadEntry{headEntry(headA, -3*time.Hour, func(h *pb.ReviewHeadEntry) { h.Owner = "user:mallory" })}},
		{name: "another bot is ignored", heads: []*pb.ReviewHeadEntry{headEntry(headA, -3*time.Hour, func(h *pb.ReviewHeadEntry) { h.BotId = "other" })}},
		{name: "an invalid completion time is ignored", heads: []*pb.ReviewHeadEntry{headEntry(headA, 0, func(h *pb.ReviewHeadEntry) { h.CompletedAt = nil })}},
		{name: "a read error holds as unknown evidence", err: errors.New("denied"), heads: []*pb.ReviewHeadEntry{headEntry(headA, -3*time.Hour)}, hold: HoldUnknownEvidence},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, in, _, st, inbox := dispatchFixture()
			in.Responsibility.QuietPeriod = nil
			st.heads, st.headsErr = tc.heads, tc.err
			out, err := d.Run(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			if hasRelease(out.Decision, ReleaseNewHead) != tc.newer {
				t.Fatalf("new_head = %v, want %v: %+v", !tc.newer, tc.newer, out.Decision)
			}
			if tc.hold != "" {
				if out.Decision.Eligible || !slices.Contains(out.Decision.Holds, tc.hold) || !slices.Contains(out.Decision.Unknown, SourceHistory) || inbox.posts != 0 {
					t.Fatalf("a failed history read did not hold: %+v posts=%d", out.Decision, inbox.posts)
				}
				return
			}
			if !out.Decision.Eligible || inbox.posts != 1 {
				t.Fatalf("expected a dispatch: %+v", out.Decision)
			}
		})
	}
}

func TestDispatcherFollowUpUsesTheEarlierHeadReview(t *testing.T) {
	d, in, rd, st, inbox := dispatchFixture()
	in.Responsibility.QuietPeriod = nil
	in.Responsibility.FollowUpTimeout = durationpb.New(24 * time.Hour)
	st.heads = []*pb.ReviewHeadEntry{headEntry(headA, -time.Hour)}
	rd.reviews.Items = []github.Review{{User: github.Actor{Login: reviewer}, State: "CHANGES_REQUESTED", SubmittedAt: at(-time.Hour)}}
	out, err := d.Run(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Decision.Eligible || !slices.Contains(out.Decision.Holds, HoldAwaitingAuthor) || inbox.posts != 0 {
		t.Fatalf("follow-up baseline ignored the earlier review: %+v", out.Decision)
	}
	st.heads = []*pb.ReviewHeadEntry{headEntry(headA, -48*time.Hour)}
	rd.reviews.Items[0].SubmittedAt = at(-48 * time.Hour)
	out, err = d.Run(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Decision.Eligible || !hasRelease(out.Decision, ReleaseFollowUpTimeout) {
		t.Fatalf("follow-up timeout did not run from the earlier review: %+v", out.Decision)
	}
}

// stackFixture stacks the fixture pull request on pull request 5 whose head is the child's pinned base commit.
func stackFixture(policy pb.ReviewStackPolicy) (Dispatcher, DispatchInput, *fakeReader, *dispatchState, memory.ReviewKey) {
	d, in, rd, st, _ := dispatchFixture()
	in.Responsibility.QuietPeriod = nil
	in.Responsibility.StackPolicy = policy
	rd.prs[0].Base.Ref = "feature"
	base := summary("feature", "acme/app", "")
	base.Number = stackBasePR
	rd.list.PullRequests = []github.PullRequestSummary{base}
	key := memory.ReviewKey{Owner: "user:owner", BotID: "flint", Repository: "acme/app", PRNumber: stackBasePR, HeadSHA: baseSHA, BaseSHA: headA, ProfileSkill: "pr-review", ProfileVersion: "1.0.2"}
	return d, in, rd, st, key
}

// baseReceipts is a fully reviewed base: one COMPLETE slice and the head-complete marker listing it.
func baseReceipts(key memory.ReviewKey, edit ...func(*pb.ReviewReceipt)) []*pb.ReviewReceipt {
	mk := func(slice string, covered []string) *pb.ReviewReceipt {
		r := &pb.ReviewReceipt{Owner: key.Owner, BotId: key.BotID, Repository: key.Repository, PrNumber: key.PRNumber, HeadSha: key.HeadSHA, BaseSha: key.BaseSHA, ProfileSkill: key.ProfileSkill, ProfileVersion: key.ProfileVersion, SliceId: slice, CoveredPaths: covered, RecheckHeadSha: key.HeadSHA, RecheckBaseSha: key.BaseSHA, Status: pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE, CreatedAt: timestamppb.New(t0.Add(-time.Hour))}
		for _, f := range edit {
			f(r)
		}
		return r
	}
	return []*pb.ReviewReceipt{mk(sliceA, nil), mk(HeadCompleteSlice, []string{sliceA})}
}

func TestDispatcherStackedBaseRelease(t *testing.T) {
	reviewed := pb.ReviewStackPolicy_REVIEW_STACK_POLICY_BASE_MERGED_OR_REVIEWED
	merged := pb.ReviewStackPolicy_REVIEW_STACK_POLICY_BASE_MERGED
	cases := []struct {
		name    string
		policy  pb.ReviewStackPolicy
		setup   func(*fakeReader, *dispatchState, memory.ReviewKey)
		holds   bool
		reviews bool
	}{
		{name: "a reviewed base releases its child", policy: reviewed, setup: func(_ *fakeReader, st *dispatchState, k memory.ReviewKey) {
			st.keyed = map[memory.ReviewKey][]*pb.ReviewReceipt{k: baseReceipts(k)}
		}},
		{name: "a reviewed base does not release under base_merged", policy: merged, setup: func(_ *fakeReader, st *dispatchState, k memory.ReviewKey) {
			st.keyed = map[memory.ReviewKey][]*pb.ReviewReceipt{k: baseReceipts(k)}
		}, holds: true},
		{name: "an unreviewed base holds", policy: reviewed, setup: func(*fakeReader, *dispatchState, memory.ReviewKey) {}, holds: true},
		{name: "a base whose head moved after review holds", policy: reviewed, setup: func(rd *fakeReader, st *dispatchState, k memory.ReviewKey) {
			st.keyed = map[memory.ReviewKey][]*pb.ReviewReceipt{k: baseReceipts(k)}
			rd.list.PullRequests[0].Head.SHA = headB
		}, holds: true},
		{name: "a marker without its slice receipt holds", policy: reviewed, setup: func(_ *fakeReader, st *dispatchState, k memory.ReviewKey) {
			st.keyed = map[memory.ReviewKey][]*pb.ReviewReceipt{k: baseReceipts(k)[1:]}
		}, holds: true},
		{name: "a malformed marker holds", policy: reviewed, setup: func(_ *fakeReader, st *dispatchState, k memory.ReviewKey) {
			recs := baseReceipts(k)
			second := baseReceipts(k, func(r *pb.ReviewReceipt) {
				if r.SliceId == sliceA {
					r.SliceId = sliceB
				}
			})[0]
			recs[1].CoveredPaths = []string{sliceB, sliceA}
			st.keyed = map[memory.ReviewKey][]*pb.ReviewReceipt{k: {recs[1], recs[0], second}}
		}, holds: true},
		{name: "a partial slice holds", policy: reviewed, setup: func(_ *fakeReader, st *dispatchState, k memory.ReviewKey) {
			recs := baseReceipts(k)
			recs[0].Status = pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL
			st.keyed = map[memory.ReviewKey][]*pb.ReviewReceipt{k: recs}
		}, holds: true},
		{name: "another profile version's markers are ignored", policy: reviewed, setup: func(_ *fakeReader, st *dispatchState, k memory.ReviewKey) {
			st.keyed = map[memory.ReviewKey][]*pb.ReviewReceipt{k: baseReceipts(k, func(r *pb.ReviewReceipt) { r.ProfileVersion = "9.9.9" })}
		}, holds: true},
		{name: "another owner's markers are ignored", policy: reviewed, setup: func(_ *fakeReader, st *dispatchState, k memory.ReviewKey) {
			st.keyed = map[memory.ReviewKey][]*pb.ReviewReceipt{k: baseReceipts(k, func(r *pb.ReviewReceipt) { r.Owner = "user:mallory" })}
		}, holds: true},
		{name: "another bot's markers are ignored", policy: reviewed, setup: func(_ *fakeReader, st *dispatchState, k memory.ReviewKey) {
			st.keyed = map[memory.ReviewKey][]*pb.ReviewReceipt{k: baseReceipts(k, func(r *pb.ReviewReceipt) { r.BotId = "other" })}
		}, holds: true},
		{name: "another pull request's markers are ignored", policy: reviewed, setup: func(_ *fakeReader, st *dispatchState, k memory.ReviewKey) {
			st.keyed = map[memory.ReviewKey][]*pb.ReviewReceipt{k: baseReceipts(k, func(r *pb.ReviewReceipt) { r.PrNumber = 9 })}
		}, holds: true},
		{name: "a read error keeps the hold", policy: reviewed, setup: func(_ *fakeReader, st *dispatchState, k memory.ReviewKey) {
			st.keyed = map[memory.ReviewKey][]*pb.ReviewReceipt{k: baseReceipts(k)}
			st.keyedErrors = map[memory.ReviewKey]error{k: errors.New("no quorum")}
		}, holds: true},
		{name: "a merged base needs no marker under base_merged", policy: merged, setup: func(rd *fakeReader, _ *dispatchState, _ memory.ReviewKey) {
			rd.list.PullRequests[0].MergedAt = "2026-12-01T00:00:00Z"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, in, rd, st, key := stackFixture(tc.policy)
			tc.setup(rd, st, key)
			out, err := d.Run(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			if held := slices.Contains(out.Decision.Holds, HoldStackedBase); held != tc.holds {
				t.Fatalf("stacked_base hold = %v, want %v: %+v", held, tc.holds, out.Decision)
			}
			if !tc.holds && !out.Decision.Eligible {
				t.Fatalf("child not released: %+v", out.Decision)
			}
		})
	}
}

func TestDispatcherDormantHistoryMatchesToday(t *testing.T) {
	d, in, _, st, _ := dispatchFixture()
	in.Responsibility.QuietPeriod = nil
	out, err := d.Run(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Decision.Eligible || len(out.Decision.Releases) != 0 || len(out.Decision.Unknown) != 0 || len(st.decisions) != 1 {
		t.Fatalf("an empty index changed the decision: %+v", out.Decision)
	}
}

// otherVersionHeads is n entries for the fixture's pull request under another profile version.
func otherVersionHeads(n int) []*pb.ReviewHeadEntry {
	out := make([]*pb.ReviewHeadEntry, n)
	for i := range out {
		out[i] = headEntry(headA, -time.Duration(i+1)*time.Minute, func(h *pb.ReviewHeadEntry) { h.ProfileVersion = "2.0.0" })
	}
	return out
}

func TestDispatcherSaturatedWindowWithoutAMatchHolds(t *testing.T) {
	outstanding := func(rd *fakeReader) {
		rd.reviews.Items = []github.Review{{User: github.Actor{Login: reviewer}, State: "CHANGES_REQUESTED", SubmittedAt: at(-time.Hour)}}
	}
	cases := []struct {
		name     string
		heads    []*pb.ReviewHeadEntry
		holds    []HoldReason
		eligible bool
	}{
		{name: "a full window with the profile's entry evicted holds", heads: otherVersionHeads(memory.MaxReviewHeadsPerPR), holds: []HoldReason{HoldUnknownEvidence}},
		{name: "a full window holding a matching entry still uses it", heads: append(otherVersionHeads(memory.MaxReviewHeadsPerPR-1), headEntry(headA, -time.Hour)), holds: []HoldReason{HoldAwaitingAuthor}},
		{name: "a window that is not full behaves as a first review", heads: otherVersionHeads(memory.MaxReviewHeadsPerPR - 1), eligible: true},
		{name: "a full window whose only match is the current head on an old base holds", heads: append(otherVersionHeads(memory.MaxReviewHeadsPerPR-1), headEntry(headB, -30*time.Minute, func(h *pb.ReviewHeadEntry) { h.BaseSha = strings.Repeat("d", 40) })), holds: []HoldReason{HoldUnknownEvidence}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, in, rd, st, inbox := dispatchFixture()
			in.Responsibility.QuietPeriod = nil
			in.Responsibility.FollowUpTimeout = durationpb.New(24 * time.Hour)
			outstanding(rd)
			st.heads = tc.heads
			out, err := d.Run(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			if out.Decision.Eligible != tc.eligible || !slices.Equal(out.Decision.Holds, tc.holds) || (tc.eligible != (inbox.posts == 1)) {
				t.Fatalf("unexpected decision: %+v posts=%d", out.Decision, inbox.posts)
			}
			if tc.holds != nil && tc.holds[0] == HoldUnknownEvidence && !slices.Contains(out.Decision.Unknown, SourceHistory) {
				t.Fatalf("the decision does not say why: %+v", out.Decision)
			}
		})
	}
}

func TestDispatcherHistoryStartsAtContract14(t *testing.T) {
	for _, off := range []bool{true, false} {
		t.Run(map[bool]string{true: "contract 13", false: "contract 14"}[off], func(t *testing.T) {
			d, in, _, st, key := stackFixture(pb.ReviewStackPolicy_REVIEW_STACK_POLICY_BASE_MERGED_OR_REVIEWED)
			st.historyOff = off
			st.keyed = map[memory.ReviewKey][]*pb.ReviewReceipt{key: baseReceipts(key)}
			st.heads = []*pb.ReviewHeadEntry{headEntry(headA, -3*time.Hour)}
			out, err := d.Run(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			if held := slices.Contains(out.Decision.Holds, HoldStackedBase); held != off {
				t.Fatalf("stacked_base hold = %v at history off = %v: %+v", held, off, out.Decision)
			}
			if hasRelease(out.Decision, ReleaseNewHead) == off {
				t.Fatalf("new_head release = %v at history off = %v", !off, off)
			}
		})
	}
}
