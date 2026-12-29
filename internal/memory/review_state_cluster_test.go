package memory

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type reviewVoter struct {
	id        string
	dir       string
	key       crypto.Key
	store     *Store
	node      *RaftNode
	transport *raft.InmemTransport
	reviews   *ReviewStateStore
}

type reviewVoters []*reviewVoter

func (vs reviewVoters) start(t *testing.T, bootstrap bool) {
	t.Helper()
	for _, v := range vs {
		_, v.transport = raft.NewInmemTransport(raft.ServerAddress(v.id))
	}
	for _, a := range vs {
		for _, b := range vs {
			if a != b {
				a.transport.Connect(raft.ServerAddress(b.id), b.transport)
			}
		}
	}
	for i, v := range vs {
		store, err := OpenStore(filepath.Join(v.dir, "state.db"), v.key)
		if err != nil {
			t.Fatal(err)
		}
		if bootstrap {
			if err := store.loadDB().Update(func(tx *bolt.Tx) error { return activateContract(tx, contractReviewState, store.cipher) }); err != nil {
				t.Fatal(err)
			}
		}
		v.store = store
		v.node, err = NewRaft(RaftConfig{
			NodeID: v.id, LocalAddr: raft.ServerAddress(v.id), DataDir: v.dir, Transport: v.transport, Bootstrap: bootstrap && i == 0,
			HeartbeatTimeout: testRaftHeartbeatTimeout, ElectionTimeout: testRaftElectionTimeout, LeaderLeaseTimeout: testRaftHeartbeatTimeout,
		}, NewFSM(store))
		if err != nil {
			t.Fatal(err)
		}
		v.reviews = NewReviewStateStore(v.node, store)
	}
}

func (v *reviewVoter) stop() {
	_ = v.node.Shutdown()
	_ = v.store.Close()
	_ = v.transport.Close()
}

func (vs reviewVoters) leader(t *testing.T) *reviewVoter {
	t.Helper()
	deadline := time.Now().Add(testRaftTimeout)
	for time.Now().Before(deadline) {
		for _, v := range vs {
			if v.node != nil && v.node.IsLeader() {
				waitTestRaftLeader(t, v.node)
				return v
			}
		}
		time.Sleep(testRaftPollInterval)
	}
	t.Fatal("no leader elected")
	return nil
}

func (vs reviewVoters) waitConverged(t *testing.T, live ...*reviewVoter) {
	t.Helper()
	leader := vs.leader(t)
	want := leader.node.fsm.lastApplied()
	for _, v := range live {
		for v.node.fsm.lastApplied() < want {
			time.Sleep(testRaftPollInterval)
		}
	}
}

func reviewRaw(t *testing.T, v *reviewVoter, bucket, key string) []byte {
	t.Helper()
	raw, err := v.store.Get(bucket, key)
	if err != nil {
		t.Fatalf("%s: %s/%s: %v", v.id, bucket, key, err)
	}
	return raw
}

// newReviewVoters starts three voters a/b/c with directories and keys, bootstraps the
// cluster with a leader, then adds the two followers and waits for convergence.
func newReviewVoters(t *testing.T) reviewVoters {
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
	return voters
}

func TestReviewStateSurvivesFailoverRestartAndSnapshot(t *testing.T) {
	voters := newReviewVoters(t)

	key := testReviewKey()
	first := voters[0].reviews
	first.now = func() time.Time { return testReviewTime }
	observed, err := first.Observe(t.Context(), testObservation(key))
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := first.PutReceipt(t.Context(), testReceipt(key, "s1", pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE))
	if err != nil {
		t.Fatal(err)
	}
	seedLiveAndRetiredResponsibilities(t, first)
	obsKey, receiptKey := reviewObservationKey(observed), reviewReceiptKey(receipt)
	voters.waitConverged(t, voters...)
	wantObs, wantReceipt := reviewRaw(t, voters[0], BucketReviewObservations, obsKey), reviewRaw(t, voters[0], BucketReviewReceipts, receiptKey)
	wantResponsibilities := reviewResponsibilityBytes(t, voters[0])
	assertSame := func(stage string, live ...*reviewVoter) {
		t.Helper()
		for _, v := range live {
			if got := reviewRaw(t, v, BucketReviewObservations, obsKey); !bytes.Equal(got, wantObs) {
				t.Fatalf("%s: %s observation differs", stage, v.id)
			}
			if got := reviewRaw(t, v, BucketReviewReceipts, receiptKey); !bytes.Equal(got, wantReceipt) {
				t.Fatalf("%s: %s receipt differs", stage, v.id)
			}
			if got := reviewResponsibilityBytes(t, v); !slices.EqualFunc(got, wantResponsibilities, bytes.Equal) {
				t.Fatalf("%s: %s responsibility or retired record differs", stage, v.id)
			}
		}
	}
	assertSame("replicated", voters...)

	transferControlLeader(t, voters[0].node, voters[1].node)
	voters[0].stop()
	voters[0].node = nil
	live := voters[1:]
	if leader := live.leader(t); leader == nil {
		t.Fatal("no leader after the old one stopped")
	}
	for _, v := range live {
		v.reviews.now = func() time.Time { return testReviewTime.Add(48 * time.Hour) }
		again, err := v.reviews.Observe(t.Context(), testObservation(key))
		if err != nil || !again.FirstSeenAt.AsTime().Equal(testReviewTime) {
			t.Fatalf("observe on %s after failover: %v %v", v.id, again, err)
		}
	}
	assertSame("after leader loss", live...)

	for _, v := range live {
		if err := v.node.Raft.Snapshot().Error(); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range live {
		v.stop()
		v.node = nil
	}
	voters.start(t, false)
	leader := voters.leader(t)
	voters.waitConverged(t, voters...)
	assertSame("after restarting every node", voters...)
	leader.reviews.now = func() time.Time { return testReviewTime.Add(72 * time.Hour) }
	again, err := leader.reviews.Observe(t.Context(), testObservation(key))
	if err != nil || !again.FirstSeenAt.AsTime().Equal(testReviewTime) {
		t.Fatalf("observe after restart: %v %v", again, err)
	}
	if got := collectReview(t, leader.reviews.Receipts(t.Context(), key)); len(got) != 1 || got[0].Status != pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE {
		t.Fatalf("receipts after restart: %v", got)
	}

	var image bytes.Buffer
	if err := leader.store.WriteSnapshot(&image); err != nil {
		t.Fatal(err)
	}
	restored, err := OpenStore(filepath.Join(t.TempDir(), "restored.db"), leader.key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	if err := restored.RestoreFromSnapshot(&image); err != nil {
		t.Fatal(err)
	}
	restoredVoter := &reviewVoter{id: "restored", store: restored}
	assertSame("restored from snapshot", restoredVoter)
	assertRetiredAfterRestore(t, restored)
}

func seedLiveAndRetiredResponsibilities(t *testing.T, store *ReviewStateStore) {
	t.Helper()
	if _, err := store.SaveResponsibility(t.Context(), testResponsibility("keep-1")); err != nil {
		t.Fatal(err)
	}
	retired, err := store.SaveResponsibility(t.Context(), testResponsibility("gone-1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendDecision(t.Context(), testReviewDecision("gone-1", testReviewTime)); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteResponsibility(t.Context(), testReviewOwner, testReviewBot, "gone-1", retired.Revision); err != nil {
		t.Fatal(err)
	}
}

func reviewResponsibilityBytes(t *testing.T, v *reviewVoter) [][]byte {
	t.Helper()
	return [][]byte{reviewRaw(t, v, BucketReviewResponsibilities, "keep-1"), reviewRaw(t, v, BucketReviewResponsibilitiesRetired, "gone-1")}
}

func assertRetiredAfterRestore(t *testing.T, restored *Store) {
	t.Helper()
	raw, err := proto.Marshal(responsibilityEntry(pb.LogOp_LOG_OP_CLAIM, testResponsibility("gone-1"), 0))
	if err != nil {
		t.Fatal(err)
	}
	if err, _ := NewFSM(restored).Apply(&raft.Log{Data: raw}).(error); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("recreate after restore: %v", err)
	}
}
