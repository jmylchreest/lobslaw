package memory

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const (
	testReviewOwner = "user:alice"
	testReviewBot   = "reviewer"
	testReviewRepo  = "acme/widgets"
	testReviewHead  = "0123456789abcdef0123456789abcdef01234567"
	testReviewBase  = "fedcba9876543210fedcba9876543210fedcba98"
)

var testReviewTime = time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)

func testReviewKey() ReviewKey {
	return ReviewKey{Owner: testReviewOwner, BotID: testReviewBot, Repository: testReviewRepo, PRNumber: 7, HeadSHA: testReviewHead, BaseSHA: testReviewBase, ProfileSkill: "pr-review", ProfileVersion: "1.0.0"}
}

func testObservation(key ReviewKey) *pb.ReviewObservation {
	return &pb.ReviewObservation{Owner: key.Owner, BotId: key.BotID, Repository: key.Repository, PrNumber: key.PRNumber, HeadSha: key.HeadSHA, BaseSha: key.BaseSHA, ProfileSkill: key.ProfileSkill, ProfileVersion: key.ProfileVersion, ResponsibilityRevision: 1}
}

func testReceipt(key ReviewKey, slice string, status pb.ReviewReceiptStatus) *pb.ReviewReceipt {
	r := &pb.ReviewReceipt{Owner: key.Owner, BotId: key.BotID, Repository: key.Repository, PrNumber: key.PRNumber, HeadSha: key.HeadSHA, BaseSha: key.BaseSHA, ProfileSkill: key.ProfileSkill, ProfileVersion: key.ProfileVersion, ResponsibilityRevision: 1, SliceId: slice, Perspective: "correctness", Status: status, CoveredPaths: []string{"a.go"}, TaskId: "task-1", InboxId: "inbox-1", ReceiptCallIds: []string{"call-1"}, CreatedAt: timestamppb.New(testReviewTime)}
	if status == pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE {
		r.RecheckHeadSha, r.RecheckBaseSha = key.HeadSHA, key.BaseSHA
	}
	return r
}

func testResponsibility(id string) *pb.ReviewResponsibility {
	return &pb.ReviewResponsibility{Id: id, Owner: testReviewOwner, BotId: testReviewBot, Repositories: []string{testReviewRepo}, ProfileSkill: "pr-review", ProfileVersion: "1.0.0", QuietPeriod: durationpb.New(time.Hour), FollowUpTimeout: durationpb.New(24 * time.Hour), StackPolicy: pb.ReviewStackPolicy_REVIEW_STACK_POLICY_BASE_MERGED, SlicePolicy: &pb.ReviewSlicePolicy{MaxFilesPerSlice: 10, Perspectives: []string{"correctness"}}, Mode: pb.ReviewMode_REVIEW_MODE_SHADOW}
}

func testReviewDecision(id string, at time.Time) *pb.ReviewDecision {
	k := testReviewKey()
	return &pb.ReviewDecision{ResponsibilityId: id, Owner: k.Owner, BotId: k.BotID, Repository: k.Repository, PrNumber: k.PRNumber, HeadSha: k.HeadSHA, BaseSha: k.BaseSHA, ProfileSkill: k.ProfileSkill, ProfileVersion: k.ProfileVersion, ResponsibilityRevision: 1, Holds: []string{"QuietPeriod"}, EvaluatedAt: timestamppb.New(at), Mode: pb.ReviewMode_REVIEW_MODE_SHADOW}
}

func newReviewStack(t *testing.T, active uint32) (*Service, *ReviewStateStore) {
	t.Helper()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, active)
	store := NewReviewStateStore(svc.raft, svc.store)
	store.now = func() time.Time { return testReviewTime }
	return svc, store
}

func collectReview[T any](t *testing.T, seq func(func(T, error) bool)) []T {
	t.Helper()
	var out []T
	for rec, err := range seq {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, rec)
	}
	return out
}

func TestReviewStateRefusedBelowContract11(t *testing.T) {
	t.Parallel()
	svc, store := newReviewStack(t, 10)
	key := testReviewKey()
	// Ordered: a decision needs its responsibility to exist first.
	writes := []struct {
		name  string
		write func() error
	}{
		{"observation", func() error { _, err := store.Observe(t.Context(), testObservation(key)); return err }},
		{"receipt", func() error {
			_, err := store.PutReceipt(t.Context(), testReceipt(key, "s1", pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL))
			return err
		}},
		{"responsibility", func() error { _, err := store.SaveResponsibility(t.Context(), testResponsibility("r1")); return err }},
		{"decision", func() error { return store.AppendDecision(t.Context(), testReviewDecision("r1", testReviewTime)) }},
	}
	for _, w := range writes {
		if err := w.write(); err == nil || !strings.Contains(err.Error(), "requires active data contract 11") {
			t.Fatalf("%s write below contract 11: %v", w.name, err)
		}
	}
	for _, bucket := range reviewBuckets {
		if _, err := svc.store.Get(bucket, "x"); err == nil || IsNotFound(err) {
			t.Fatalf("bucket %s exists below contract 11: %v", bucket, err)
		}
	}
	activateProvenanceContract(t, svc, 11)
	for _, w := range writes {
		if err := w.write(); err != nil {
			t.Fatalf("%s write at contract 11: %v", w.name, err)
		}
	}
}

func TestReviewStateStrictValidation(t *testing.T) {
	t.Parallel()
	entries := []*pb.LogEntry{
		{Op: pb.LogOp_LOG_OP_PUT, Id: "o", Payload: &pb.LogEntry_ReviewObservation{ReviewObservation: testObservation(testReviewKey())}},
		{Op: pb.LogOp_LOG_OP_PUT, Id: "r", Payload: &pb.LogEntry_ReviewReceipt{ReviewReceipt: &pb.ReviewReceipt{}}},
		{Op: pb.LogOp_LOG_OP_CLAIM, Id: "p", Payload: &pb.LogEntry_ReviewResponsibility{ReviewResponsibility: testResponsibility("p")}},
		{Op: pb.LogOp_LOG_OP_PUT, Id: "d", Payload: &pb.LogEntry_ReviewDecision{ReviewDecision: &pb.ReviewDecision{}}},
	}
	for _, entry := range entries {
		if err := validateContractEntry(entry, dataformat.ContractState{Active: 10}); err == nil {
			t.Fatalf("%T accepted at contract 10", entry.Payload)
		}
		if err := validateContractEntry(entry, dataformat.ContractState{Active: 11}); err != nil {
			t.Fatalf("%T refused at contract 11: %v", entry.Payload, err)
		}
	}
	for _, kind := range []string{BucketReviewResponsibilities, BucketReviewObservations, BucketReviewReceipts, BucketReviewDecisions} {
		if _, err := findArchiveKind(kind); err == nil {
			t.Fatalf("archive accepts review kind %q", kind)
		}
	}
	fields := pb.File_lobslaw_v1_lobslaw_proto.Messages().ByName("LogEntry").Fields()
	for _, name := range []string{"review_responsibility", "review_observation", "review_receipt", "review_decision"} {
		if c := fieldContract(fields.ByName(protoreflect.Name(name))); c != contractReviewState {
			t.Fatalf("%s gated at contract %d", name, c)
		}
	}
}

func TestReviewStateBucketsAbsentBelow11(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 10)
	db := svc.store.loadDB()
	if err := db.Update(func(tx *bolt.Tx) error { _, err := tx.CreateBucket([]byte(BucketReviewReceipts)); return err }); err != nil {
		t.Fatal(err)
	}
	err := db.View(func(tx *bolt.Tx) error { _, err := validateStateFormat(tx, svc.store.cipher, false); return err })
	if err == nil || !strings.Contains(err.Error(), "contract below 11") {
		t.Fatalf("review bucket below 11 validated: %v", err)
	}
}

func TestReviewObservationCreateIfAbsent(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 11)
	key := testReviewKey()
	first, err := store.Observe(t.Context(), testObservation(key))
	if err != nil {
		t.Fatal(err)
	}
	if !first.FirstSeenAt.AsTime().Equal(testReviewTime) {
		t.Fatalf("first seen %v", first.FirstSeenAt.AsTime())
	}
	store.now = func() time.Time { return testReviewTime.Add(time.Hour) }
	again, err := store.Observe(t.Context(), testObservation(key))
	if err != nil || !proto.Equal(first, again) {
		t.Fatalf("second observe changed the record: %v %v", again, err)
	}
	got, err := store.GetObservation(t.Context(), key)
	if err != nil || !proto.Equal(first, got) {
		t.Fatalf("get: %v %v", got, err)
	}
	mismatches := map[string]func(*ReviewKey){
		"owner":   func(k *ReviewKey) { k.Owner = "user:bob" },
		"bot":     func(k *ReviewKey) { k.BotID = "other" },
		"repo":    func(k *ReviewKey) { k.Repository = "acme/other" },
		"pr":      func(k *ReviewKey) { k.PRNumber = 8 },
		"head":    func(k *ReviewKey) { k.HeadSHA = testReviewBase },
		"base":    func(k *ReviewKey) { k.BaseSHA = testReviewHead },
		"skill":   func(k *ReviewKey) { k.ProfileSkill = "other" },
		"version": func(k *ReviewKey) { k.ProfileVersion = "2.0.0" },
	}
	for name, mutate := range mismatches {
		other := key
		mutate(&other)
		if _, err := store.GetObservation(t.Context(), other); !errors.Is(err, ErrReviewNotFound) {
			t.Fatalf("%s mismatch read: %v", name, err)
		}
	}
	bad := testObservation(key)
	bad.HeadSha = strings.ToUpper(testReviewHead)
	if _, err := store.Observe(t.Context(), bad); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("uppercase sha accepted: %v", err)
	}
	bad = testObservation(key)
	bad.Repository = "Acme/Widgets"
	if _, err := store.Observe(t.Context(), bad); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("mixed-case repository accepted: %v", err)
	}
}

func TestReviewReceiptsCreateOnceAndList(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 11)
	key := testReviewKey()
	partial := testReceipt(key, "s1", pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL)
	partial.MissingPaths = []string{"rules.md"}
	if _, err := store.PutReceipt(t.Context(), partial); err != nil {
		t.Fatal(err)
	}
	complete := testReceipt(key, "s1", pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE)
	kept, err := store.PutReceipt(t.Context(), complete)
	if err != nil || kept.Status != pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL {
		t.Fatalf("existing receipt replaced: %v %v", kept, err)
	}
	if _, err := store.PutReceipt(t.Context(), testReceipt(key, "s2", pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE)); err != nil {
		t.Fatal(err)
	}
	other := key
	other.HeadSHA = testReviewBase
	if _, err := store.PutReceipt(t.Context(), testReceipt(other, "s1", pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE)); err != nil {
		t.Fatal(err)
	}
	got := collectReview(t, store.Receipts(t.Context(), key))
	if len(got) != 2 {
		t.Fatalf("receipts for head: %d", len(got))
	}
	slices.SortFunc(got, func(a, b *pb.ReviewReceipt) int { return strings.Compare(a.SliceId, b.SliceId) })
	if got[0].SliceId != "s1" || got[1].SliceId != "s2" {
		t.Fatalf("slices %q %q", got[0].SliceId, got[1].SliceId)
	}
	forged := testReceipt(key, "s3", pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE)
	forged.RecheckHeadSha = testReviewBase
	if _, err := store.PutReceipt(t.Context(), forged); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("complete receipt with a moved head accepted: %v", err)
	}
	forged = testReceipt(key, "s3", pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE)
	forged.MissingPaths = []string{"x"}
	if _, err := store.PutReceipt(t.Context(), forged); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("complete receipt with missing paths accepted: %v", err)
	}
}

func TestReviewResponsibilityCAS(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 11)
	saved, err := store.SaveResponsibility(t.Context(), testResponsibility("resp-1"))
	if err != nil || saved.Revision != 1 {
		t.Fatalf("create: %v %v", saved, err)
	}
	if _, err := store.SaveResponsibility(t.Context(), testResponsibility("resp-1")); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("second create at revision 0: %v", err)
	}
	saved.Mode, saved.ModeChangedBy, saved.ModeReason = pb.ReviewMode_REVIEW_MODE_ACTIVE, "user:alice", "cutover"
	saved.OwnAuthorRepositories = []string{testReviewRepo}
	updated, err := store.SaveResponsibility(t.Context(), saved)
	if err != nil || updated.Revision != 2 {
		t.Fatalf("update: %v %v", updated, err)
	}
	got, err := store.GetResponsibility(t.Context(), testReviewOwner, testReviewBot, "resp-1")
	if err != nil || !proto.Equal(got, updated) {
		t.Fatalf("read updated responsibility: %v %v, want %v", got, err, updated)
	}
	if _, err := store.SaveResponsibility(t.Context(), saved); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	hijack := testResponsibility("resp-1")
	hijack.Owner, hijack.Revision = "user:bob", updated.Revision
	if _, err := store.SaveResponsibility(t.Context(), hijack); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("cross-owner update: %v", err)
	}
	if _, err := store.GetResponsibility(t.Context(), "user:bob", testReviewBot, "resp-1"); !errors.Is(err, ErrReviewNotFound) {
		t.Fatalf("cross-owner read: %v", err)
	}
	if _, err := store.GetResponsibility(t.Context(), testReviewOwner, "other", "resp-1"); !errors.Is(err, ErrReviewNotFound) {
		t.Fatalf("cross-bot read: %v", err)
	}
	if _, err := store.SaveResponsibility(t.Context(), testResponsibility("resp-2")); err != nil {
		t.Fatal(err)
	}
	if n := len(collectReview(t, store.ListResponsibilities(t.Context(), testReviewOwner, testReviewBot))); n != 2 {
		t.Fatalf("list by owner and bot: %d", n)
	}
	if n := len(collectReview(t, store.ListResponsibilities(t.Context(), testReviewOwner, "other"))); n != 0 {
		t.Fatalf("list for another bot: %d", n)
	}
	if n := len(collectReview(t, store.ListResponsibilities(t.Context(), "user:bob", ""))); n != 0 {
		t.Fatalf("list for another owner: %d", n)
	}
	for _, err := range store.ListResponsibilities(t.Context(), "", "") {
		if !errors.Is(err, ErrReviewInvalid) {
			t.Fatalf("list without an owner: %v", err)
		}
	}
	if err := store.DeleteResponsibility(t.Context(), testReviewOwner, testReviewBot, "resp-1", 1); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("delete at stale revision: %v", err)
	}
	if err := store.DeleteResponsibility(t.Context(), "user:bob", testReviewBot, "resp-1", 2); !errors.Is(err, ErrReviewNotFound) {
		t.Fatalf("cross-owner delete: %v", err)
	}
	if err := store.DeleteResponsibility(t.Context(), testReviewOwner, testReviewBot, "resp-1", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetResponsibility(t.Context(), testReviewOwner, testReviewBot, "resp-1"); !errors.Is(err, ErrReviewNotFound) {
		t.Fatalf("read after delete: %v", err)
	}
}

func TestReviewResponsibilityValidation(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 11)
	cases := map[string]func(*pb.ReviewResponsibility){
		"no repositories": func(r *pb.ReviewResponsibility) { r.Repositories = nil },
		"mixed case repo": func(r *pb.ReviewResponsibility) { r.Repositories = []string{"Acme/Widgets"} },
		"no mode":         func(r *pb.ReviewResponsibility) { r.Mode = pb.ReviewMode_REVIEW_MODE_UNSPECIFIED },
		"bad id":          func(r *pb.ReviewResponsibility) { r.Id = "a/b" },
		"long quiet":      func(r *pb.ReviewResponsibility) { r.QuietPeriod = durationpb.New(MaxReviewDuration + time.Second) },
		"negative quiet":  func(r *pb.ReviewResponsibility) { r.QuietPeriod = durationpb.New(-time.Second) },
		"too many checks": func(r *pb.ReviewResponsibility) {
			r.RequiredChecks = make([]string, MaxReviewListEntries+1)
		},
		"no skill": func(r *pb.ReviewResponsibility) { r.ProfileSkill = "" },
	}
	for name, mutate := range cases {
		r := testResponsibility("v1")
		mutate(r)
		if _, err := store.SaveResponsibility(t.Context(), r); !errors.Is(err, ErrReviewInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestReviewResponsibilityCapacity(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 11)
	for i := range MaxReviewResponsibilitiesPerOwner {
		if _, err := store.SaveResponsibility(t.Context(), testResponsibility(fmt.Sprintf("cap-%d", i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.SaveResponsibility(t.Context(), testResponsibility("cap-over")); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("over the per-owner cap: %v", err)
	}
}

func responsibilityEntry(op pb.LogOp, rec *pb.ReviewResponsibility, revision uint64) *pb.LogEntry {
	return &pb.LogEntry{Op: op, Id: rec.Id, ExpectedRevision: &revision, Payload: &pb.LogEntry_ReviewResponsibility{ReviewResponsibility: rec}}
}

func decisionCount(t *testing.T, svc *Service, id string) int {
	t.Helper()
	n := 0
	if err := svc.store.ForEachPrefix(BucketReviewDecisions, reviewDecisionPrefix(id), func(string, []byte) error { n++; return nil }); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestReviewResponsibilityIDIsNeverReused(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 11)
	original, err := store.SaveResponsibility(t.Context(), testResponsibility("reuse-1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteResponsibility(t.Context(), testReviewOwner, testReviewBot, "reuse-1", original.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveResponsibility(t.Context(), testResponsibility("reuse-1")); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("recreate at revision 0: %v", err)
	}
	stale := proto.Clone(original).(*pb.ReviewResponsibility)
	stale.Mode, stale.ModeReason = pb.ReviewMode_REVIEW_MODE_ACTIVE, "delayed update"
	if _, err := store.SaveResponsibility(t.Context(), stale); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("delayed update after delete: %v", err)
	}
	for revision := range uint64(3) {
		if _, err := store.SaveResponsibility(t.Context(), &pb.ReviewResponsibility{Id: "reuse-1", Owner: testReviewOwner, BotId: testReviewBot, Revision: revision, Repositories: []string{testReviewRepo}, ProfileSkill: "pr-review", ProfileVersion: "1.0.0", Mode: pb.ReviewMode_REVIEW_MODE_SHADOW}); !errors.Is(err, ErrClaimConflict) {
			t.Fatalf("claim at revision %d on a retired ID: %v", revision, err)
		}
	}
	delayedDelete := responsibilityEntry(pb.LogOp_LOG_OP_DELETE, &pb.ReviewResponsibility{Id: "reuse-1", Owner: testReviewOwner, BotId: testReviewBot}, original.Revision)
	if err := store.propose(t.Context(), delayedDelete); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("delayed delete after retirement: %v", err)
	}
	if err := store.DeleteResponsibility(t.Context(), testReviewOwner, testReviewBot, "reuse-1", original.Revision); !errors.Is(err, ErrReviewNotFound) {
		t.Fatalf("delete through the store after retirement: %v", err)
	}
	if _, err := store.GetResponsibility(t.Context(), testReviewOwner, testReviewBot, "reuse-1"); !errors.Is(err, ErrReviewNotFound) {
		t.Fatalf("retired read: %v", err)
	}
	if n := len(collectReview(t, store.ListResponsibilities(t.Context(), testReviewOwner, ""))); n != 0 {
		t.Fatalf("retired record listed: %d", n)
	}
}

func TestReviewRetiredIDsDoNotCountTowardCapacity(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 11)
	for i := range MaxReviewResponsibilitiesPerOwner {
		saved, err := store.SaveResponsibility(t.Context(), testResponsibility(fmt.Sprintf("cap-%d", i)))
		if err != nil {
			t.Fatal(err)
		}
		if i < MaxReviewResponsibilitiesPerOwner/2 {
			if err := store.DeleteResponsibility(t.Context(), testReviewOwner, testReviewBot, saved.Id, saved.Revision); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := range MaxReviewResponsibilitiesPerOwner / 2 {
		if _, err := store.SaveResponsibility(t.Context(), testResponsibility(fmt.Sprintf("fresh-%d", i))); err != nil {
			t.Fatalf("retired IDs used capacity at %d: %v", i, err)
		}
	}
	if _, err := store.SaveResponsibility(t.Context(), testResponsibility("fresh-over")); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("live responsibilities over the cap: %v", err)
	}
}

// seedUnreadableRetired writes undecodable records so any scan of the retired bucket would fail.
func seedUnreadableRetired(tb testing.TB, store *Store, n int) {
	tb.Helper()
	if err := store.loadDB().Update(func(tx *bolt.Tx) error {
		bkt := tx.Bucket([]byte(BucketReviewResponsibilitiesRetired))
		for i := range n {
			if err := bkt.Put([]byte(fmt.Sprintf("old-%d", i)), []byte("not a sealed record")); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		tb.Fatal(err)
	}
}

func TestReviewCreateAndListNeverWalkRetiredRecords(t *testing.T) {
	t.Parallel()
	svc, store := newReviewStack(t, 11)
	const retired = 2000
	seedUnreadableRetired(t, svc.store, retired)
	live := 0
	if err := svc.store.ForEach(BucketReviewResponsibilities, func(string, []byte) error { live++; return nil }); err != nil || live != 0 {
		t.Fatalf("live bucket holds %d records: %v", live, err)
	}
	for i := range 3 {
		if _, err := store.SaveResponsibility(t.Context(), testResponsibility(fmt.Sprintf("new-%d", i))); err != nil {
			t.Fatalf("create with %d retired IDs: %v", retired, err)
		}
	}
	if n := len(collectReview(t, store.ListResponsibilities(t.Context(), testReviewOwner, ""))); n != 3 {
		t.Fatalf("listed %d live responsibilities", n)
	}
}

func TestReviewDecisionsBindToALiveResponsibility(t *testing.T) {
	t.Parallel()
	svc, store := newReviewStack(t, 11)
	if err := store.AppendDecision(t.Context(), testReviewDecision("missing-1", testReviewTime)); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("decision for a missing responsibility: %v", err)
	}
	saved, err := store.SaveResponsibility(t.Context(), testResponsibility("bound-1"))
	if err != nil {
		t.Fatal(err)
	}
	foreignOwner := testReviewDecision("bound-1", testReviewTime)
	foreignOwner.Owner = "user:bob"
	foreignBot := testReviewDecision("bound-1", testReviewTime)
	foreignBot.BotId = "other"
	for name, d := range map[string]*pb.ReviewDecision{"owner": foreignOwner, "bot": foreignBot} {
		if err := store.AppendDecision(t.Context(), d); !errors.Is(err, ErrClaimConflict) {
			t.Fatalf("decision with another %s: %v", name, err)
		}
	}
	if n := decisionCount(t, svc, "bound-1"); n != 0 {
		t.Fatalf("refused decisions stored: %d", n)
	}
	if err := store.AppendDecision(t.Context(), testReviewDecision("bound-1", testReviewTime)); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteResponsibility(t.Context(), testReviewOwner, testReviewBot, "bound-1", saved.Revision); err != nil {
		t.Fatal(err)
	}
	if n := decisionCount(t, svc, "bound-1"); n != 0 {
		t.Fatalf("decisions survived the delete: %d", n)
	}
	if err := store.AppendDecision(t.Context(), testReviewDecision("bound-1", testReviewTime.Add(time.Minute))); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("decision for a retired responsibility: %v", err)
	}
	if n := decisionCount(t, svc, "bound-1"); n != 0 {
		t.Fatalf("decision stored for a retired responsibility: %d", n)
	}
}

func TestReviewDecisionsKeepNewest(t *testing.T) {
	t.Parallel()
	_, store := newReviewStack(t, 11)
	if _, err := store.SaveResponsibility(t.Context(), testResponsibility("dec-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveResponsibility(t.Context(), testResponsibility("dec-10")); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendDecision(t.Context(), testReviewDecision("dec-10", testReviewTime)); err != nil {
		t.Fatal(err)
	}
	const extra = 5
	for i := range MaxReviewDecisionsPerResponsibility + extra {
		if err := store.AppendDecision(t.Context(), testReviewDecision("dec-1", testReviewTime.Add(time.Duration(i)*time.Minute))); err != nil {
			t.Fatal(err)
		}
	}
	got := collectReview(t, store.Decisions(t.Context(), testReviewOwner, testReviewBot, "dec-1"))
	if len(got) != MaxReviewDecisionsPerResponsibility {
		t.Fatalf("retained %d decisions", len(got))
	}
	newest := testReviewTime.Add(time.Duration(MaxReviewDecisionsPerResponsibility+extra-1) * time.Minute)
	oldest := testReviewTime.Add(time.Duration(extra) * time.Minute)
	if !got[0].EvaluatedAt.AsTime().Equal(newest) || !got[len(got)-1].EvaluatedAt.AsTime().Equal(oldest) {
		t.Fatalf("window %v..%v", got[len(got)-1].EvaluatedAt.AsTime(), got[0].EvaluatedAt.AsTime())
	}
	if n := len(collectReview(t, store.Decisions(t.Context(), testReviewOwner, testReviewBot, "dec-10"))); n != 1 {
		t.Fatalf("a sibling responsibility lost decisions: %d", n)
	}
	for _, err := range store.Decisions(t.Context(), "user:bob", testReviewBot, "dec-1") {
		if !errors.Is(err, ErrReviewNotFound) {
			t.Fatalf("cross-owner decisions: %v", err)
		}
	}
	eligible := testReviewDecision("dec-1", testReviewTime)
	eligible.Eligible = true
	if err := store.AppendDecision(t.Context(), eligible); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("eligible decision with holds accepted: %v", err)
	}
}

func TestReviewStateFSMRejectsForgedEntries(t *testing.T) {
	t.Parallel()
	svc, _ := newReviewStack(t, 11)
	obs := testObservation(testReviewKey())
	obs.FirstSeenAt = timestamppb.New(testReviewTime)
	cases := map[string]*pb.LogEntry{
		"wrong key":       {Op: pb.LogOp_LOG_OP_PUT, Id: "forged", Payload: &pb.LogEntry_ReviewObservation{ReviewObservation: obs}},
		"observation del": {Op: pb.LogOp_LOG_OP_DELETE, Id: reviewObservationKey(obs), Payload: &pb.LogEntry_ReviewObservation{ReviewObservation: obs}},
		"claim no rev":    {Op: pb.LogOp_LOG_OP_CLAIM, Id: "r1", Payload: &pb.LogEntry_ReviewResponsibility{ReviewResponsibility: testResponsibility("r1")}},
	}
	for name, entry := range cases {
		if err := svc.applyEntry(t.Context(), entry); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if _, err := svc.store.Get(BucketReviewObservations, "forged"); !IsNotFound(err) {
		t.Fatalf("forged observation stored: %v", err)
	}
}

func BenchmarkReviewStateApply(b *testing.B) {
	key, err := crypto.GenerateKey()
	if err != nil {
		b.Fatal(err)
	}
	store, err := OpenStore(filepath.Join(b.TempDir(), "state.db"), key)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = store.Close() })
	if err := store.loadDB().Update(func(tx *bolt.Tx) error { return activateContract(tx, contractReviewState, store.cipher) }); err != nil {
		b.Fatal(err)
	}
	fsm := NewFSM(store)
	reviewKey := testReviewKey()
	marshal := func(entry *pb.LogEntry) []byte {
		raw, err := proto.Marshal(entry)
		if err != nil {
			b.Fatal(err)
		}
		return raw
	}
	apply := func(raw []byte) {
		if err, _ := fsm.Apply(&raft.Log{Data: raw}).(error); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("observation", func(b *testing.B) {
		var n uint64
		for b.Loop() {
			n++
			k := reviewKey
			k.PRNumber = n
			obs := testObservation(k)
			obs.FirstSeenAt = timestamppb.New(testReviewTime)
			b.StopTimer()
			raw := marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: reviewObservationKey(obs), Payload: &pb.LogEntry_ReviewObservation{ReviewObservation: obs}})
			b.StartTimer()
			apply(raw)
		}
	})
	b.Run("receipt", func(b *testing.B) {
		var n uint64
		for b.Loop() {
			n++
			k := reviewKey
			k.PRNumber = n
			r := testReceipt(k, "s1", pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE)
			b.StopTimer()
			raw := marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: reviewReceiptKey(r), Payload: &pb.LogEntry_ReviewReceipt{ReviewReceipt: r}})
			b.StartTimer()
			apply(raw)
		}
	})
	for _, retired := range []int{0, 10000} {
		b.Run(fmt.Sprintf("capacity check with %d retired", retired), func(b *testing.B) {
			store, err := OpenStore(filepath.Join(b.TempDir(), "state.db"), key)
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = store.Close() })
			if err := store.loadDB().Update(func(tx *bolt.Tx) error { return activateContract(tx, contractReviewState, store.cipher) }); err != nil {
				b.Fatal(err)
			}
			seedUnreadableRetired(b, store, retired)
			capFSM := NewFSM(store)
			for b.Loop() {
				if err := capFSM.checkReviewResponsibilityCapacity(testReviewOwner); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	b.Run("decision at cap", func(b *testing.B) {
		apply(marshal(responsibilityEntry(pb.LogOp_LOG_OP_CLAIM, testResponsibility("bench"), 0)))
		for i := range MaxReviewDecisionsPerResponsibility {
			d := testReviewDecision("bench", testReviewTime.Add(time.Duration(i)*time.Second))
			apply(marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: reviewDecisionKey(d), Payload: &pb.LogEntry_ReviewDecision{ReviewDecision: d}}))
		}
		var n int
		for b.Loop() {
			n++
			d := testReviewDecision("bench", testReviewTime.Add(time.Duration(MaxReviewDecisionsPerResponsibility+n)*time.Second))
			b.StopTimer()
			raw := marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: reviewDecisionKey(d), Payload: &pb.LogEntry_ReviewDecision{ReviewDecision: d}})
			b.StartTimer()
			apply(raw)
		}
	})
}
