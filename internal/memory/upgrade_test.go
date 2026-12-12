package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"

	"github.com/hashicorp/raft"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestUpgradeControlCannotUseOrdinaryProposal(t *testing.T) {
	node, fsm := newTestRaft(t)
	raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_Upgrade{Upgrade: &pb.UpgradeCommand{Action: "prepare", Target: 2, TransitionId: "bypass"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := node.Apply(raw, time.Second); err == nil {
		t.Fatal("accepted upgrade through ordinary/forwarded proposal")
	}
	if fsm.Failure() != nil {
		t.Fatal("invalid proposal reached committed FSM", fsm.Failure())
	}
	state, err := fsm.store.ContractState()
	if err != nil || state.Prepared != nil || state.Active != 2 {
		t.Fatal(state, err)
	}
	if _, err := node.ChangeUpgrade(context.Background(), &pb.ChangeUpgradeRequest{Action: "prepare", TransitionId: "unsupported", Target: 99}); err == nil {
		t.Fatal("accepted unknown target")
	}
}

func TestUpgradeFenceRefusesOlderStartupWithoutMutation(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state.db")
	store, err := OpenStore(path, key)
	if err != nil {
		t.Fatal(err)
	}
	future := dataformat.ContractState{Active: 1, Prepared: &dataformat.Transition{ID: "pending", Target: 99, MembershipIndex: 1, Members: []string{"a"}, Index: 2}}
	raw, err := json.Marshal(future)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.loadDB().Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte(formatBucket)).Put([]byte(contractKey), raw) }); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if opened, err := OpenStore(path, key); err == nil {
		_ = opened.Close()
		t.Fatal("ignored durable restart fence")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("rejected startup modified source")
	}
}

func TestSnapshotFreezesStateAtCapture(t *testing.T) {
	store := replayStore(t)
	fsm := NewFSM(store)
	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Release()
	if err := store.Put(BucketPolicyRules, "after-capture", []byte("later")); err != nil {
		t.Fatal(err)
	}
	sink := &failureSnapshotSink{}
	if err := snap.Persist(sink); err != nil {
		t.Fatal(err)
	}
	destination, err := OpenStore(filepath.Join(t.TempDir(), "state.db"), store.key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = destination.Close() }()
	if err := destination.RestoreFromSnapshot(bytes.NewReader(sink.Bytes())); err != nil {
		t.Fatal(err)
	}
	if _, err := destination.Get(BucketPolicyRules, "after-capture"); err == nil {
		t.Fatal("snapshot contains writes after its Raft capture index")
	}
}

func TestUpgradeConflictDoesNotHaltCommittedFSM(t *testing.T) {
	node, fsm := newTestRaft(t)
	raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_Upgrade{Upgrade: &pb.UpgradeCommand{Action: "abort", TransitionId: "stale", Target: 1, MembershipIndex: 1, MemberIds: []string{"test-node"}}}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := node.applyRaw(raw, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	conflict, ok := result.(error)
	if !ok || !errors.Is(conflict, ErrUpgradeConflict) {
		t.Fatal("expected deterministic conflict", result)
	}
	if fsm.Failure() != nil {
		t.Fatal("stale operator command halted the cluster", fsm.Failure())
	}
}

func TestSnapshotCoveredLogGaps(t *testing.T) {
	logs := raft.NewInmemStore()
	for _, index := range []uint64{1, 5} {
		if err := logs.StoreLog(&raft.Log{Index: index, Term: 1, Type: raft.LogNoop}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := preflightLogs(context.Background(), logs, ""); err == nil {
		t.Fatal("accepted unexplained missing logs")
	}
	if _, err := preflightLogs(context.Background(), logs, "", 3); err == nil {
		t.Fatal("accepted a gap beyond the validated snapshot")
	}
	if _, err := preflightLogs(context.Background(), logs, "", 4); err != nil {
		t.Fatal("rejected installed snapshot gap", err)
	}
}

func TestUpgradeConfigurationFingerprintIncludesAddressAndSuffrage(t *testing.T) {
	servers := []raft.Server{{ID: "a", Address: "a:1", Suffrage: raft.Voter}, {ID: "b", Address: "b:1", Suffrage: raft.Voter}}
	digest := configurationFingerprint(servers)
	if digest != configurationFingerprint([]raft.Server{servers[1], servers[0]}) {
		t.Fatal("configuration ordering changed identity")
	}
	changed := slices.Clone(servers)
	changed[0].Address = "other:1"
	if digest == configurationFingerprint(changed) {
		t.Fatal("address change ignored")
	}
	changed = slices.Clone(servers)
	changed[0].Suffrage = raft.Nonvoter
	if digest == configurationFingerprint(changed) {
		t.Fatal("voting change ignored")
	}
}

func TestUpgradeCompletedRetryChecksTarget(t *testing.T) {
	node, fsm := newTestRaft(t)
	completed := dataformat.ContractState{
		Active: 1, Epoch: 1, CompletedID: "aborted", CompletedAction: "abort",
		Completed: &dataformat.Transition{ID: "aborted", Target: 2, MembershipIndex: 1, MembershipFingerprint: configurationFingerprint(node.ConfigurationServers()), Members: []string{"test-node"}, Index: 2},
	}
	raw, err := json.Marshal(completed)
	if err != nil {
		t.Fatal(err)
	}
	if err := fsm.store.loadDB().Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte(formatBucket)).Put([]byte(contractKey), raw) }); err != nil {
		t.Fatal(err)
	}
	if _, err := node.ChangeUpgrade(context.Background(), &pb.ChangeUpgradeRequest{Action: "abort", TransitionId: "aborted", Target: 3}); err == nil {
		t.Fatal("different target accepted as completed retry")
	}
	if _, err := node.ChangeUpgrade(context.Background(), &pb.ChangeUpgradeRequest{Action: "abort", TransitionId: "aborted", Target: 2}); err != nil {
		t.Fatal("exact retry rejected", err)
	}
	completed.Completed.MembershipFingerprint = "prior membership"
	raw, err = json.Marshal(completed)
	if err != nil {
		t.Fatal(err)
	}
	if err := fsm.store.loadDB().Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte(formatBucket)).Put([]byte(contractKey), raw) }); err != nil {
		t.Fatal(err)
	}
	if _, err := node.ChangeUpgrade(context.Background(), &pb.ChangeUpgradeRequest{Action: "abort", TransitionId: "aborted", Target: 2}); err == nil {
		t.Fatal("retry accepted after membership changed")
	}

}

func TestRemoveUpgradeMemberStoppedFollower(t *testing.T) {
	nodes := controlCluster(t)
	leader := nodes[0]
	if err := nodes[2].Shutdown(); err != nil {
		t.Fatal(err)
	}
	var probed []raft.ServerID
	leader.SetUpgradeProbe(func(ctx context.Context, member raft.Server) (*UpgradePeer, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("probe has no deadline")
		}
		probed = append(probed, member.ID)
		if member.ID != nodes[1].nodeID {
			t.Fatalf("probed %s; want remaining follower b", member.ID)
		}
		return &UpgradePeer{ID: string(member.ID)}, nil
	})
	status, err := leader.ChangeUpgrade(t.Context(), &pb.ChangeUpgradeRequest{Action: "remove", TargetNodeId: "c"})
	if err != nil || status == nil {
		t.Fatalf("remove = %v, %v", status, err)
	}
	if !slices.Equal(probed, []raft.ServerID{"b"}) {
		t.Fatalf("probed %v; want [b]", probed)
	}
	servers := leader.ConfigurationServers()
	if len(servers) != 2 || !slices.ContainsFunc(servers, func(s raft.Server) bool { return s.ID == "a" && s.Suffrage == raft.Voter }) || !slices.ContainsFunc(servers, func(s raft.Server) bool { return s.ID == "b" && s.Suffrage == raft.Voter }) {
		t.Fatalf("remaining configuration = %v", servers)
	}
	applyHandOffTestRule(t, leader, "after-removal")
}

func TestRemoveUpgradeMemberRefusals(t *testing.T) {
	nodes := controlCluster(t)
	leader := nodes[0]
	before := configurationFingerprint(leader.ConfigurationServers())
	for _, tc := range []struct{ id, want string }{
		{"", "target node id required"},
		{"a", "transfer leadership first"},
		{"unknown", "not a configured member"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			if _, err := leader.ChangeUpgrade(t.Context(), &pb.ChangeUpgradeRequest{Action: "remove", TargetNodeId: tc.id}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("remove %q = %v; want %q", tc.id, err, tc.want)
			}
		})
	}
	leader.SetUpgradeProbe(func(_ context.Context, server raft.Server) (*UpgradePeer, error) {
		for _, node := range nodes {
			if node.nodeID == server.ID {
				state, err := node.fsm.store.ContractState()
				return &UpgradePeer{ID: string(server.ID), State: state, Supported: dataformat.SupportedContracts()}, err
			}
		}
		return nil, errors.New("unknown member")
	})
	if _, err := leader.ChangeUpgrade(t.Context(), &pb.ChangeUpgradeRequest{Action: "prepare", TransitionId: "remove-freeze", Target: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := leader.ChangeUpgrade(t.Context(), &pb.ChangeUpgradeRequest{Action: "remove", TargetNodeId: "c"}); err == nil || !strings.Contains(err.Error(), "membership is frozen by upgrade remove-freeze") {
		t.Fatalf("remove while prepared = %v", err)
	}
	if after := configurationFingerprint(leader.ConfigurationServers()); before != after {
		t.Fatal("refused removal changed configuration")
	}
}

func TestRemoveUpgradeMemberRequiresRemainingMajority(t *testing.T) {
	for _, mode := range []string{"offline", "identity mismatch", "nil peer", "no probe"} {
		t.Run(mode, func(t *testing.T) {
			nodes := controlCluster(t)
			leader := nodes[0]
			if err := nodes[2].Shutdown(); err != nil {
				t.Fatal(err)
			}
			before := configurationFingerprint(leader.ConfigurationServers())
			leader.SetUpgradeProbe(func(_ context.Context, member raft.Server) (*UpgradePeer, error) {
				if member.ID != "b" {
					t.Fatalf("probed removal target: %s", member.ID)
				}
				switch mode {
				case "offline":
					if err := nodes[1].Shutdown(); err != nil {
						t.Fatal(err)
					}
					return nil, errors.New("offline")
				case "nil peer":
					return nil, nil
				default:
					return &UpgradePeer{ID: "wrong"}, nil
				}
			})
			if mode == "no probe" {
				leader.SetUpgradeProbe(nil)
			}
			_, err := leader.ChangeUpgrade(t.Context(), &pb.ChangeUpgradeRequest{Action: "remove", TargetNodeId: "c"})
			want := "remaining voters cannot form a reachable majority"
			if mode == "no probe" {
				want = "member verification unavailable"
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("remove = %v; want %q", err, want)
			}
			if after := configurationFingerprint(leader.ConfigurationServers()); before != after {
				t.Fatal("refused removal changed configuration")
			}
		})
	}
}
