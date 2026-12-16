package memory

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/raft"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const testReviewOtherOwner = "user:bob"

// seedRetiredRecords writes valid retired records straight into the bucket, as retirements under contract 11 left them.
func seedRetiredRecords(tb testing.TB, store *Store, owner string, n int) {
	tb.Helper()
	err := store.loadDB().Update(func(tx *bolt.Tx) error {
		bkt := tx.Bucket([]byte(BucketReviewResponsibilitiesRetired))
		for i := range n {
			raw, err := proto.Marshal(&pb.ReviewResponsibility{Id: fmt.Sprintf("seed-%s-%d", strings.TrimPrefix(owner, "user:"), i), Owner: owner, BotId: testReviewBot, Revision: 1})
			if err != nil {
				return err
			}
			sealed, err := store.cipher.Seal(raw)
			if err != nil {
				return err
			}
			if err := bkt.Put(fmt.Appendf(nil, "seed-%s-%d", strings.TrimPrefix(owner, "user:"), i), sealed); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
}

// activateDirect runs the activation step the replicated upgrade command runs on every replica.
func activateDirect(tb testing.TB, store *Store, target uint32) {
	tb.Helper()
	if err := store.loadDB().Update(func(tx *bolt.Tx) error { return activateContract(tx, target, store.cipher) }); err != nil {
		tb.Fatal(err)
	}
}

func retiredCountOrFatal(t *testing.T, store *Store, owner string) uint64 {
	t.Helper()
	n, err := retiredCountOf(store, owner)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func saveAndRetire(t *testing.T, store *ReviewStateStore, owner, id string) error {
	t.Helper()
	rec := testResponsibility(id)
	rec.Owner = owner
	saved, err := store.SaveResponsibility(t.Context(), rec)
	if err != nil {
		return err
	}
	return store.DeleteResponsibility(t.Context(), owner, testReviewBot, saved.Id, saved.Revision)
}

func TestReviewRetirementBoundStartsAtContract12(t *testing.T) {
	t.Parallel()
	svc, store := newReviewStack(t, 11)
	seedRetiredRecords(t, svc.store, testReviewOwner, MaxReviewRetiredPerOwner+3)
	live := testResponsibility("live-1")
	liveSaved, err := store.SaveResponsibility(t.Context(), live)
	if err != nil {
		t.Fatalf("create over the bound below contract 12: %v", err)
	}
	if err := saveAndRetire(t, store, testReviewOwner, "gone-1"); err != nil {
		t.Fatalf("create and retire below contract 12: %v", err)
	}
	if _, err := svc.store.Get(BucketReviewRetiredCounts, "x"); err == nil || IsNotFound(err) {
		t.Fatalf("counts bucket exists below contract 12: %v", err)
	}
	if n, err := store.RetiredResponsibilities(t.Context(), testReviewOwner); err != nil || n != 0 {
		t.Fatalf("count below contract 12 = %d, %v", n, err)
	}

	activateProvenanceContract(t, svc, 12)
	if got, want := retiredCountOrFatal(t, svc.store, testReviewOwner), uint64(MaxReviewRetiredPerOwner+4); got != want {
		t.Fatalf("backfilled count = %d, want %d", got, want)
	}
	if _, err := store.SaveResponsibility(t.Context(), testResponsibility("over-1")); !errors.Is(err, ErrReviewInvalid) || !strings.Contains(err.Error(), "retirement limit") {
		t.Fatalf("create over the bound: %v", err)
	}
	other := testResponsibility("other-1")
	other.Owner = testReviewOtherOwner
	if _, err := store.SaveResponsibility(t.Context(), other); err != nil {
		t.Fatalf("another owner is bound by this one's retirements: %v", err)
	}
	if err := store.DeleteResponsibility(t.Context(), testReviewOwner, testReviewBot, liveSaved.Id, liveSaved.Revision); err != nil {
		t.Fatalf("delete over the bound: %v", err)
	}
	if got, want := retiredCountOrFatal(t, svc.store, testReviewOwner), uint64(MaxReviewRetiredPerOwner+5); got != want {
		t.Fatalf("count after a delete over the bound = %d, want %d", got, want)
	}
	if got := retiredCountOrFatal(t, svc.store, testReviewOtherOwner); got != 0 {
		t.Fatalf("other owner count = %d", got)
	}
}

func TestReviewRetirementBoundIsEnforcedAtTheCap(t *testing.T) {
	t.Parallel()
	svc, store := newReviewStack(t, 11)
	seedRetiredRecords(t, svc.store, testReviewOwner, MaxReviewRetiredPerOwner-1)
	activateProvenanceContract(t, svc, 12)
	first, err := store.SaveResponsibility(t.Context(), testResponsibility("live-a"))
	if err != nil {
		t.Fatalf("create under the bound: %v", err)
	}
	second, err := store.SaveResponsibility(t.Context(), testResponsibility("live-b"))
	if err != nil {
		t.Fatalf("second create under the bound: %v", err)
	}
	for i, rec := range []*pb.ReviewResponsibility{first, second} {
		if err := store.DeleteResponsibility(t.Context(), testReviewOwner, testReviewBot, rec.Id, rec.Revision); err != nil {
			t.Fatalf("delete %d at the bound: %v", i, err)
		}
	}
	if got := retiredCountOrFatal(t, svc.store, testReviewOwner); got != MaxReviewRetiredPerOwner+1 {
		t.Fatalf("count = %d", got)
	}
	if _, err := store.SaveResponsibility(t.Context(), testResponsibility("live-c")); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("create at the bound: %v", err)
	}
	// An update of an existing record is not a create, so the bound never blocks edits.
	other := testResponsibility("edit-1")
	other.Owner = testReviewOtherOwner
	saved, err := store.SaveResponsibility(t.Context(), other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveResponsibility(t.Context(), saved); err != nil {
		t.Fatalf("update: %v", err)
	}
}

func TestReviewRetirementActivationCountsEachOwner(t *testing.T) {
	t.Parallel()
	svc, store := newReviewStack(t, 11)
	seedRetiredRecords(t, svc.store, testReviewOwner, 3)
	seedRetiredRecords(t, svc.store, testReviewOtherOwner, 2)
	if err := saveAndRetire(t, store, testReviewOwner, "gone-1"); err != nil {
		t.Fatal(err)
	}
	activateProvenanceContract(t, svc, 12)
	for owner, want := range map[string]uint64{testReviewOwner: 4, testReviewOtherOwner: 2, "user:carol": 0} {
		if got := retiredCountOrFatal(t, svc.store, owner); got != want {
			t.Fatalf("%s count = %d, want %d", owner, got, want)
		}
	}
	if err := saveAndRetire(t, store, testReviewOwner, "gone-2"); err != nil {
		t.Fatal(err)
	}
	raw, err := svc.store.Get(BucketReviewRetiredCounts, reviewRetiredCountKey(testReviewOwner))
	if err != nil || len(raw) != reviewRetiredCountSize || !bytes.Equal(raw, []byte{0, 0, 0, 0, 0, 0, 0, 5}) {
		t.Fatalf("stored count = %v, %v", raw, err)
	}
	if !validReviewRetiredCountKey([]byte(reviewRetiredCountKey(testReviewOwner))) {
		t.Fatal("count key is not a fixed-width hash")
	}
	if got, err := store.RetiredResponsibilities(t.Context(), testReviewOwner); err != nil || got != 5 {
		t.Fatalf("RetiredResponsibilities = %d, %v", got, err)
	}
}

func TestReviewRetirementStateValidation(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 11)
	db := svc.store.loadDB()
	validate := func() error {
		return db.View(func(tx *bolt.Tx) error { _, err := validateStateFormat(tx, svc.store.cipher, true); return err })
	}
	if err := db.Update(func(tx *bolt.Tx) error { _, err := tx.CreateBucket([]byte(BucketReviewRetiredCounts)); return err }); err != nil {
		t.Fatal(err)
	}
	if err := validate(); err == nil || !strings.Contains(err.Error(), "contract below 12") {
		t.Fatalf("counts bucket below 12 validated: %v", err)
	}
	if err := db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte(BucketReviewRetiredCounts)) }); err != nil {
		t.Fatal(err)
	}
	activateProvenanceContract(t, svc, 12)
	if err := validate(); err != nil {
		t.Fatalf("empty counts at 12: %v", err)
	}
	if err := svc.store.Put(BucketReviewRetiredCounts, reviewRetiredCountKey(testReviewOwner), []byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	if err := validate(); err == nil || !strings.Contains(err.Error(), "invalid review retired count") {
		t.Fatalf("short count validated: %v", err)
	}
	if err := svc.store.Put(BucketReviewRetiredCounts, reviewRetiredCountKey(testReviewOwner), make([]byte, reviewRetiredCountSize)); err != nil {
		t.Fatal(err)
	}
	if err := svc.store.Put(BucketReviewRetiredCounts, "not-a-hash", make([]byte, reviewRetiredCountSize)); err != nil {
		t.Fatal(err)
	}
	if err := validate(); err == nil || !strings.Contains(err.Error(), "invalid review retired count key") {
		t.Fatalf("bad key validated: %v", err)
	}
}

func TestReviewRetirementBucketAbsentBelow12(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 11)
	if _, err := svc.store.Get(BucketReviewRetiredCounts, "x"); err == nil || IsNotFound(err) {
		t.Fatalf("counts bucket exists at contract 11: %v", err)
	}
	if bucketAbsent(BucketReviewRetiredCounts, 12) || !bucketAbsent(BucketReviewRetiredCounts, 11) || bucketAbsent(BucketReviewResponsibilitiesRetired, 11) {
		t.Fatal("bucket presence does not follow the contract")
	}
}

func TestReviewRetirementStateIsIdenticalAcrossVoters(t *testing.T) {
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

	// Every voter starts at contract 11 with the same history, then retires through Raft.
	for _, v := range voters {
		seedRetiredRecords(t, v.store, testReviewOwner, MaxReviewRetiredPerOwner-3)
	}
	for i := range 2 {
		if err := saveAndRetire(t, voters[0].reviews, testReviewOwner, fmt.Sprintf("pre-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	voters.waitConverged(t, voters...)
	for _, v := range voters {
		if n, _ := v.reviews.RetiredResponsibilities(t.Context(), testReviewOwner); n != 0 {
			t.Fatalf("%s counted a retirement below contract 12", v.id)
		}
		activateDirect(t, v.store, contractReviewRetirement)
	}
	want := uint64(MaxReviewRetiredPerOwner - 1)
	counts := func(stage string, live ...*reviewVoter) {
		t.Helper()
		var first []byte
		for _, v := range live {
			got := reviewRaw(t, v, BucketReviewRetiredCounts, reviewRetiredCountKey(testReviewOwner))
			if n := retiredCountOrFatal(t, v.store, testReviewOwner); n != want {
				t.Fatalf("%s: %s count = %d, want %d", stage, v.id, n, want)
			}
			if first == nil {
				first = got
			} else if !bytes.Equal(first, got) {
				t.Fatalf("%s: %s count bytes differ", stage, v.id)
			}
		}
	}
	counts("backfilled", voters...)

	leader := voters.leader(t)
	if err := saveAndRetire(t, leader.reviews, testReviewOwner, "post-1"); err != nil {
		t.Fatal(err)
	}
	want++
	voters.waitConverged(t, voters...)
	counts("retired through Raft", voters...)

	transferControlLeader(t, voters[0].node, voters[1].node)
	voters[0].stop()
	voters[0].node = nil
	live := voters[1:]
	if _, err := live.leader(t).reviews.SaveResponsibility(t.Context(), testResponsibility("over-failover")); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("create at the bound after failover: %v", err)
	}
	counts("after leader loss", live...)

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
	counts("after restarting every node", voters...)
	if _, err := restarted.reviews.SaveResponsibility(t.Context(), testResponsibility("over-restart")); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("create at the bound after restart: %v", err)
	}
	other := testResponsibility("other-1")
	other.Owner = testReviewOtherOwner
	if _, err := restarted.reviews.SaveResponsibility(t.Context(), other); err != nil {
		t.Fatalf("another owner after restart: %v", err)
	}

	var image bytes.Buffer
	if err := restarted.store.WriteSnapshot(&image); err != nil {
		t.Fatal(err)
	}
	restored, err := OpenStore(filepath.Join(t.TempDir(), "restored.db"), restarted.key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	if err := restored.RestoreFromSnapshot(&image); err != nil {
		t.Fatal(err)
	}
	counts("restored from snapshot", restarted, &reviewVoter{id: "restored", store: restored})
	raw, err := proto.Marshal(responsibilityEntry(pb.LogOp_LOG_OP_CLAIM, testResponsibility("over-restore"), 0))
	if err != nil {
		t.Fatal(err)
	}
	if err, _ := NewFSM(restored).Apply(&raft.Log{Data: raw}).(error); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("create at the bound on the restored store: %v", err)
	}
}

func BenchmarkReviewRetirementCreateCheck(b *testing.B) {
	key, err := crypto.GenerateKey()
	if err != nil {
		b.Fatal(err)
	}
	for _, retired := range []int{0, 10000} {
		b.Run(fmt.Sprintf("%d retired", retired), func(b *testing.B) {
			store, err := OpenStore(filepath.Join(b.TempDir(), "state.db"), key)
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = store.Close() })
			activateDirect(b, store, contractReviewState)
			// Another owner's retirements, so the measured owner stays under the bound.
			seedRetiredRecords(b, store, "bench-other-owner", retired)
			activateDirect(b, store, contractReviewRetirement)
			fsm := NewFSM(store)
			for b.Loop() {
				if err := fsm.checkReviewResponsibilityCapacity(testReviewOwner); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
