package memory_test

// This harness runs separate baseline and candidate test binaries. It exercises
// real encrypted stores, gRPC transport, snapshots and process restarts; it does
// not simulate an old node by changing a capability variable in a new binary.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	"github.com/jmylchreest/lobslaw/internal/grpcinterceptors"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	"github.com/jmylchreest/lobslaw/pkg/mtls"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/rafttransport"
)

type rollingConfig struct {
	ID, Addr, Dir, CertDir string
	Bootstrap              bool
}
type rollingRPC struct {
	pb.UnimplementedNodeServiceServer
	node  *memory.RaftNode
	store *memory.Store
}

func (s *rollingRPC) verifyWorkAudience(omitted bool) (*pb.ChangeUpgradeResponse, error) {
	raw, err := s.store.Get(memory.BucketScheduledTasks, "rolling-audience")
	if err != nil {
		return nil, err
	}
	var rec pb.ScheduledTaskRecord
	if err := proto.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	if omitted {
		if rec.SharedConversation != nil {
			return nil, fmt.Errorf("work audience persisted before activation")
		}
	} else if rec.SharedConversation == nil || !rec.GetSharedConversation() {
		return nil, fmt.Errorf("work audience was not replicated")
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

func (s *rollingRPC) verifyConnectorProvenance(omitted bool) (*pb.ChangeUpgradeResponse, error) {
	raw, err := s.store.Get(memory.BucketScheduledTasks, "rolling-provenance")
	if err != nil {
		return nil, err
	}
	var rec pb.ScheduledTaskRecord
	if err := proto.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	want := pb.ConnectorProvenance_CONNECTOR_PROVENANCE_DERIVED
	if omitted {
		want = pb.ConnectorProvenance_CONNECTOR_PROVENANCE_UNSPECIFIED
	}
	if rec.ConnectorProvenance != want {
		return nil, fmt.Errorf("connector provenance = %v, want %v", rec.ConnectorProvenance, want)
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

func (s *rollingRPC) verifyExposedActions(omitted bool) (*pb.ChangeUpgradeResponse, error) {
	raw, err := s.store.Get(memory.BucketBots, "rolling-exposed-actions")
	if err != nil {
		return nil, err
	}
	var rec pb.BotRecord
	if err := proto.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	want := "deny"
	if omitted {
		want = ""
	}
	if rec.ExposedActions != want {
		return nil, fmt.Errorf("exposed actions = %q, want %q", rec.ExposedActions, want)
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

func (s *rollingRPC) verifyUntrustedExposure(omitted bool) (*pb.ChangeUpgradeResponse, error) {
	raw, err := s.store.Get(memory.BucketScheduledTasks, "rolling-exposure")
	if err != nil {
		return nil, err
	}
	var rec pb.ScheduledTaskRecord
	if err := proto.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	if rec.UntrustedExposure == omitted {
		return nil, fmt.Errorf("untrusted exposure = %v, omitted = %v", rec.UntrustedExposure, omitted)
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

func (s *rollingRPC) GetPeers(context.Context, *pb.GetPeersRequest) (*pb.GetPeersResponse, error) {
	return &pb.GetPeersResponse{}, nil
}
func (s *rollingRPC) AddMember(_ context.Context, r *pb.AddMemberRequest) (*pb.AddMemberResponse, error) {
	err := s.node.AddVoter(raft.ServerID(r.NodeId), raft.ServerAddress(r.Address))
	return &pb.AddMemberResponse{Accepted: err == nil}, err
}
func (s *rollingRPC) Propose(_ context.Context, r *pb.ProposeRequest) (*pb.ProposeResponse, error) {
	res, err := s.node.Apply(r.Entry, 5*time.Second)
	if err == nil {
		if e, ok := res.(error); ok {
			err = e
		}
	}
	return &pb.ProposeResponse{}, err
}
func (s *rollingRPC) UpgradeStatus(context.Context, *pb.UpgradeStatusRequest) (*pb.UpgradeStatusResponse, error) {
	return s.node.UpgradeStatus()
}

// featureAction serves the per-contract write and verification actions.
func (s *rollingRPC) featureAction(action string) (*pb.ChangeUpgradeResponse, bool, error) {
	var resp *pb.ChangeUpgradeResponse
	var err error
	switch action {
	case "seed-task-restart":
		resp, err = s.seedTaskRestart()
	case "restart-linked-task":
		resp, err = s.restartLinkedTask()
	case "test-task-restart":
		_, _, err = s.rollingRestartRecords(true)
		resp = &pb.ChangeUpgradeResponse{}
	case "test-review-inbox-admission":
		inbox := memory.NewInboxService(s.node, s.store, 0)
		var admitted bool
		admitted, err = inbox.ReviewInboxAdmitted("rolling-worker", "rolling-review")
		if err == nil && !admitted {
			err = errors.New("review inbox marker has not replicated")
		}
		resp = &pb.ChangeUpgradeResponse{}
	case "write-review-history-before":
		resp, err = s.writeReviewHistoryBefore()
	case "write-review-history":
		resp, err = s.writeReviewHistory()
	case "test-review-history", "test-review-history-unindexed":
		resp, err = s.verifyReviewHistory(action == "test-review-history-unindexed")
	case "write-review-state":
		resp, err = s.writeReviewState()
	case "write-review-retirements":
		resp, err = s.writeReviewRetirements()
	case "write-review-retirement-bound":
		resp, err = s.writeReviewRetirementBound()
	case "test-review-retirements", "test-review-retirements-uncounted":
		resp, err = s.verifyReviewRetirements(action == "test-review-retirements-uncounted")
	case "test-review-state":
		resp, err = s.verifyReviewState()
	case "test-work-restrictions", "test-work-restrictions-omitted":
		resp, err = s.verifyWorkRestrictions(action == "test-work-restrictions-omitted")
	case "test-local-only":
		resp, err = s.verifyLocalOnly()
	case "test-restrictions-pre":
		resp, err = s.verifyRestrictionsPre()
	case "test-exposed-actions", "test-exposed-actions-omitted":
		resp, err = s.verifyExposedActions(action == "test-exposed-actions-omitted")
	case "test-untrusted-exposure", "test-untrusted-exposure-omitted":
		resp, err = s.verifyUntrustedExposure(action == "test-untrusted-exposure-omitted")
	case "test-connector-provenance", "test-connector-provenance-omitted":
		resp, err = s.verifyConnectorProvenance(action == "test-connector-provenance-omitted")
	case "test-work-audience", "test-work-audience-omitted":
		resp, err = s.verifyWorkAudience(action == "test-work-audience-omitted")
	default:
		return nil, false, nil
	}
	return resp, true, err
}

func (s *rollingRPC) ChangeUpgrade(ctx context.Context, r *pb.ChangeUpgradeRequest) (*pb.ChangeUpgradeResponse, error) {
	if resp, handled, err := s.featureAction(r.Action); handled {
		return resp, err
	}

	if r.Action == "test-member-ready" {
		if ready, status := s.node.MemberReady(); !ready {
			return nil, errors.New(status)
		}
		out, err := s.node.UpgradeStatus()
		return &pb.ChangeUpgradeResponse{Status: out}, err
	}

	if r.Action == "test-watch-state" {
		raw, err := s.store.Get(memory.BucketCommitments, "rolling-watch")
		if err != nil {
			return nil, err
		}
		var c pb.AgentCommitment
		if err := proto.Unmarshal(raw, &c); err != nil {
			return nil, err
		}
		if !proto.Equal(c.Watch, &pb.WatchState{Digest: "d", Observation: "£212.00"}) {
			return nil, fmt.Errorf("watch state was not replicated: %v", c.Watch)
		}
		return &pb.ChangeUpgradeResponse{}, nil
	}
	if r.Action == "test-drain-outbox" {
		for _, id := range []string{"before-outbox", "after-outbox"} {
			if _, err := s.store.Get(memory.BucketEmbedOutbox, id); err != nil {
				return nil, fmt.Errorf("source %s was not queued: %w", id, err)
			}
		}
		svc := memory.NewService(s.node, s.store, nil)
		svc.SetEmbedder(rollingEmbedder{})
		if _, err := svc.DreamRunner().Run(ctx); err != nil {
			return nil, err
		}
		depth, failed, err := s.store.EmbedOutboxStats()
		if err != nil || failed != 0 {
			return nil, fmt.Errorf("outbox did not drain: %d/%d %v", depth, failed, err)
		}
		for _, id := range []string{"before-outbox", "after-outbox"} {
			if _, err := s.store.Get(memory.BucketEmbedOutbox, id); !memory.IsNotFound(err) {
				return nil, fmt.Errorf("source %s remains queued: %v", id, err)
			}
		}
		indexed := make(map[string]int)
		if err := s.store.ForEach(memory.BucketVectorRecords, func(_ string, raw []byte) error {
			var vector pb.VectorRecord
			if err := proto.Unmarshal(raw, &vector); err != nil {
				return err
			}
			if len(vector.Embedding) > 0 {
				for _, id := range vector.SourceIds {
					indexed[id]++
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
		if indexed["before-outbox"] != 1 || indexed["after-outbox"] != 1 {
			return nil, fmt.Errorf("legacy/new memories not indexed exactly once: %v", indexed)
		}
		out, err := s.node.UpgradeStatus()
		return &pb.ChangeUpgradeResponse{Status: out}, err
	}
	if r.Action == "test-auto-step" {
		plan, err := s.node.PlanAutomaticUpgrade(ctx)
		if err != nil {
			return nil, err
		}
		out, err := s.node.ChangeAutomaticUpgrade(ctx, plan)
		return &pb.ChangeUpgradeResponse{Status: out}, err
	}
	if r.Action == "test-snapshot" {
		if err := s.node.Raft.Snapshot().Error(); err != nil {
			return nil, err
		}
		out, err := s.node.UpgradeStatus()
		return &pb.ChangeUpgradeResponse{Status: out}, err

	}
	out, err := s.node.ChangeUpgrade(ctx, r)
	return &pb.ChangeUpgradeResponse{Status: out}, err
}

func TestRollingProcessHelper(t *testing.T) {
	raw := os.Getenv("LOBSLAW_ROLLING_HELPER")
	if raw == "" {
		t.Skip("subprocess only")
	}
	var cfg rollingConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	creds, err := mtls.LoadNodeCreds(filepath.Join(cfg.CertDir, "ca.pem"), filepath.Join(cfg.CertDir, cfg.ID+".cert.pem"), filepath.Join(cfg.CertDir, cfg.ID+".key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	keyBytes, err := os.ReadFile(filepath.Join(cfg.CertDir, "memory-key"))
	if err != nil {
		t.Fatal(err)
	}
	var key crypto.Key
	copy(key[:], keyBytes)
	store, err := memory.OpenStore(filepath.Join(cfg.Dir, "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	required := func() uint32 {
		state, err := store.ContractState()
		if err != nil {
			return 0
		}
		return state.Required()
	}
	opts := []grpc.DialOption{grpc.WithTransportCredentials(creds.ClientCreds()), grpc.WithChainUnaryInterceptor(grpcinterceptors.DataFormatClient(required)), grpc.WithChainStreamInterceptor(grpcinterceptors.DataFormatStreamClient(required))}
	transport, err := rafttransport.New(rafttransport.Config{LocalAddr: raft.ServerAddress(cfg.Addr), DialOpts: opts})
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(creds.ServerCreds()), grpc.ChainUnaryInterceptor(grpcinterceptors.OperatorNotAPeer(), grpcinterceptors.DataFormat(required)), grpc.ChainStreamInterceptor(grpcinterceptors.OperatorNotAPeerStream(), grpcinterceptors.DataFormatStream(required)))
	transport.Register(grpcinterceptors.PersistenceRegistrar{ServiceRegistrar: server})
	node, err := memory.NewRaft(memory.RaftConfig{
		NodeID: cfg.ID, LocalAddr: raft.ServerAddress(cfg.Addr), DataDir: cfg.Dir,
		Bootstrap: cfg.Bootstrap, Transport: transport.RaftTransport(),
		HeartbeatTimeout: rollingHeartbeatTimeout, ElectionTimeout: rollingElectionTimeout,
		LeaderLeaseTimeout: rollingHeartbeatTimeout,
	}, memory.NewFSM(store))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = node.Shutdown() }()
	reload := node.Raft.ReloadableConfig()
	reload.TrailingLogs = 1
	if err := node.Raft.ReloadConfig(reload); err != nil {
		t.Fatal(err)
	}
	node.SetAutomaticUpgradeReady(func() bool { return true })
	node.SetUpgradeProbe(func(ctx context.Context, member raft.Server) (*memory.UpgradePeer, error) {
		conn, err := grpc.NewClient(string(member.Address), opts...)
		if err != nil {
			return nil, err
		}
		defer func() { _ = conn.Close() }()
		status, err := pb.NewUpgradeServiceClient(conn).UpgradeStatus(ctx, &pb.UpgradeStatusRequest{})
		if err != nil {
			return nil, err
		}
		state := dataformat.ContractState{Active: status.ActiveContract, Epoch: status.Epoch}
		if p := status.Prepared; p != nil {
			state.Prepared = &dataformat.Transition{ID: p.TransitionId, Target: p.Target, Epoch: p.ExpectedEpoch, MembershipIndex: p.MembershipIndex, MembershipFingerprint: p.MembershipFingerprint, Members: p.MemberIds, Index: status.PreparedIndex}
		}
		return &memory.UpgradePeer{ID: status.NodeId, Supported: status.SupportedContracts, State: state, AutomaticTargets: status.AutomaticTargets, AutomaticReady: status.AutomaticReady, AppliedIndex: status.AppliedIndex}, nil
	})
	rpc := &rollingRPC{node: node, store: store}
	pb.RegisterNodeServiceServer(grpcinterceptors.PersistenceRegistrar{ServiceRegistrar: server}, rpc)
	pb.RegisterUpgradeServiceServer(server, rpc)
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Serve(ln); err != nil {
		t.Fatal(err)
	}
}

type rollingChild struct {
	cfg  rollingConfig
	cmd  *exec.Cmd
	conn *grpc.ClientConn
}

func (c *rollingChild) stop() {
	if c.cmd != nil {
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
		c.cmd = nil
	}
}
func (c *rollingChild) start(t *testing.T, binary string) {
	t.Helper()
	raw, _ := json.Marshal(c.cfg)
	cmd := exec.Command(binary, "-test.run=^TestRollingProcessHelper$", "-test.timeout=3m")
	cmd.Env = append(os.Environ(), "LOBSLAW_ROLLING_HELPER="+string(raw))
	log, err := os.CreateTemp(c.cfg.Dir, "process-*.log")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			raw, _ := os.ReadFile(log.Name())
			t.Logf("child %s: %s", c.cfg.ID, raw)
		}
	})
	cmd.Stdout = log
	cmd.Stderr = log
	if err := cmd.Start(); err != nil {
		_ = log.Close()
		t.Fatal(err)
	}
	_ = log.Close()
	c.cmd = cmd
	rollingWait(t, func() bool { _, err := c.status(); return err == nil })
}
func (c *rollingChild) status() (*pb.UpgradeStatusResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), rollingStatusTimeout)
	defer cancel()
	return pb.NewUpgradeServiceClient(c.conn).UpgradeStatus(ctx, &pb.UpgradeStatusRequest{})
}
func rollingWait(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(rollingReadyTimeout)
	for time.Now().Before(deadline) {
		if ready() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("rolling cluster did not become ready")
}
func currentRollingLeader(nodes []*rollingChild) *rollingChild {
	for _, member := range nodes {
		status, err := member.status()
		if err == nil && status.LeaderAddress == member.cfg.Addr {
			return member
		}
	}
	return nil
}

// Resolve leadership afresh, but surface preparation and fencing failures immediately.
func rollingChange(t *testing.T, nodes []*rollingChild, req *pb.ChangeUpgradeRequest) *rollingChild {
	t.Helper()
	var leader *rollingChild
	rollingWait(t, func() bool {
		leader = currentRollingLeader(nodes)
		if leader == nil {
			return false
		}
		_, err := leader.change(req)
		if err == nil {
			return true
		}
		switch status.Convert(err).Message() {
		case raft.ErrNotLeader.Error(), raft.ErrLeadershipLost.Error(), raft.ErrEnqueueTimeout.Error():
			t.Log(req.Action, err)
			return false
		default:
			t.Fatalf("%s: %v", req.Action, err)
			return false
		}
	})
	return leader
}

func (c *rollingChild) change(r *pb.ChangeUpgradeRequest) (*pb.UpgradeStatusResponse, error) {
	return c.changeWithin(r, 12*time.Second)
}

func (c *rollingChild) changeWithin(r *pb.ChangeUpgradeRequest, timeout time.Duration) (*pb.UpgradeStatusResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	reply, err := pb.NewUpgradeServiceClient(c.conn).ChangeUpgrade(ctx, r)
	return reply.GetStatus(), err
}
func (c *rollingChild) write(id string) error {
	raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: id, Payload: &pb.LogEntry_PolicyRule{PolicyRule: &pb.PolicyRule{Id: id, Subject: "user:test", Action: "memory:read", Resource: "*"}}})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = pb.NewNodeServiceClient(c.conn).Propose(ctx, &pb.ProposeRequest{Entry: raw})
	return err
}

func TestRollingMixedBinaries(t *testing.T) {
	old := os.Getenv("LOBSLAW_ROLLING_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_ROLLING_BASELINE to the compiled baseline memory test binary")
	}
	testRollingContracts(t, old, 1, 2)
}

func TestRollingEmbeddingOutbox(t *testing.T) {
	old := os.Getenv("LOBSLAW_OUTBOX_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_OUTBOX_BASELINE to the contract-2 memory test binary at 710748a")
	}
	testRollingContracts(t, old, 2, 3)
}

func TestRollingWatchState(t *testing.T) {
	old := os.Getenv("LOBSLAW_WATCH_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_WATCH_BASELINE to the contract-3 memory test binary at 19189b4")
	}
	testRollingContracts(t, old, 3, 4)
}

func TestRollingBotCapacity(t *testing.T) {
	old := os.Getenv("LOBSLAW_BOT_CAPACITY_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_BOT_CAPACITY_BASELINE to the contract-4 baseline memory test binary")
	}
	testRollingContracts(t, old, 4, 5)
}

func TestRollingReviewState(t *testing.T) {
	old := os.Getenv("LOBSLAW_REVIEW_STATE_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_REVIEW_STATE_BASELINE to the genuine contract-10 test binary")
	}
	testRollingContracts(t, old, 10, 11)
}

func TestRollingConditionalSessionWrites(t *testing.T) {
	old := os.Getenv("LOBSLAW_SESSION_CAS_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_SESSION_CAS_BASELINE to the genuine contract-15 test binary")
	}
	testRollingContracts(t, old, 15, 16)
}

func TestRollingLocalOnly(t *testing.T) {
	old := os.Getenv("LOBSLAW_LOCAL_ONLY_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_LOCAL_ONLY_BASELINE to the genuine contract-16 test binary")
	}
	testRollingContracts(t, old, 16, 17)
}

func TestRollingTaskRestart(t *testing.T) {
	old := os.Getenv("LOBSLAW_TASK_RESTART_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_TASK_RESTART_BASELINE to the genuine contract-14 test binary")
	}
	testRollingContracts(t, old, 14, 15)
}

func TestRollingReviewHistory(t *testing.T) {
	old := os.Getenv("LOBSLAW_REVIEW_HISTORY_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_REVIEW_HISTORY_BASELINE to the genuine contract-13 test binary")
	}
	testRollingContracts(t, old, 13, 14)
}

func TestRollingReviewAdmissions(t *testing.T) {
	old := os.Getenv("LOBSLAW_REVIEW_ADMISSIONS_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_REVIEW_ADMISSIONS_BASELINE to the genuine contract-12 test binary")
	}
	testRollingContracts(t, old, 12, 13)
}

func TestRollingReviewRetirement(t *testing.T) {
	old := os.Getenv("LOBSLAW_REVIEW_RETIREMENT_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_REVIEW_RETIREMENT_BASELINE to the genuine contract-11 test binary")
	}
	testRollingContracts(t, old, 11, 12)
}

func TestRollingWorkRestrictions(t *testing.T) {
	old := os.Getenv("LOBSLAW_WORK_RESTRICTIONS_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_WORK_RESTRICTIONS_BASELINE to the genuine contract-9 test binary")
	}
	testRollingContracts(t, old, 9, 10)
}

func TestRollingExposedActions(t *testing.T) {
	old := os.Getenv("LOBSLAW_EXPOSED_ACTIONS_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_EXPOSED_ACTIONS_BASELINE to the genuine contract-8 test binary")
	}
	testRollingContracts(t, old, 8, 9)
}

func TestRollingUntrustedExposure(t *testing.T) {
	old := os.Getenv("LOBSLAW_UNTRUSTED_EXPOSURE_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_UNTRUSTED_EXPOSURE_BASELINE to the genuine contract-7 test binary")
	}
	testRollingContracts(t, old, 7, 8)
}

func TestRollingConnectorProvenance(t *testing.T) {
	old := os.Getenv("LOBSLAW_CONNECTOR_PROVENANCE_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_CONNECTOR_PROVENANCE_BASELINE to the genuine contract-6 test binary")
	}
	testRollingContracts(t, old, 6, 7)
}

func TestRollingWorkAudience(t *testing.T) {
	old := os.Getenv("LOBSLAW_WORK_AUDIENCE_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_WORK_AUDIENCE_BASELINE to the contract-5 baseline memory test binary")
	}
	testRollingContracts(t, old, 5, 6)
}

func testRollingContracts(t *testing.T, old string, active, target uint32) {
	t.Helper()
	if !slices.Contains(dataformat.SupportedContracts(), target) {
		t.Skip("run parent from candidate supporting the target contract")
	}
	candidate, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	nodes := newRollingChildren(t, old)
	leader := nodes[0]
	rollingWait(t, func() bool { s, err := leader.status(); return err == nil && s.LeaderAddress == leader.cfg.Addr })
	for _, n := range nodes[1:] {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := pb.NewNodeServiceClient(leader.conn).AddMember(ctx, &pb.AddMemberRequest{NodeId: n.cfg.ID, Address: n.cfg.Addr, Voter: true})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
	}
	rollingPrepareContract(t, nodes, active)
	if err := leader.write("before"); err != nil {
		t.Fatal(err)
	}
	// Replace one follower; old leader still writes old-contract records.
	nodes[1].stop()
	nodes[1].start(t, candidate)
	if err := leader.write("mixed-old-leader"); err != nil {
		t.Fatal(err)
	}
	if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "transfer", TargetNodeId: nodes[1].cfg.ID}); err != nil {
		t.Fatal(err)
	}
	leader = nodes[1]
	rollingWait(t, func() bool { s, err := leader.status(); return err == nil && s.LeaderAddress == leader.cfg.Addr })
	if err := leader.write("mixed-new-leader"); err != nil {
		t.Fatal(err)
	}
	rollingFeatureBeforeActivation(t, leader, target)
	if err := leader.write("after-refused-feature"); err != nil {
		t.Fatal("refused proposal halted cluster", err)
	}
	prepare := &pb.ChangeUpgradeRequest{Action: "prepare", TransitionId: "feature", Target: target, ExpectedEpoch: uint64(active - 1)}
	if _, err := leader.change(prepare); err == nil {
		t.Fatal("activated with old members")
	}
	snapshotCatchup(t, leader, nodes[2], old)
	for _, i := range []int{0, 2} {
		nodes[i].stop()
		nodes[i].start(t, candidate)
	}
	// Wait for every restarted member before asking the leader to check its capabilities.
	for _, member := range nodes {
		rollingWait(t, func() bool {
			s, err := member.status()
			return err == nil && s.ActiveContract == active && slices.Contains(s.SupportedContracts, target)
		})
	}
	leader = rollingChange(t, nodes, prepare)
	if _, err := pb.NewNodeServiceClient(leader.conn).AddMember(context.Background(), &pb.AddMemberRequest{NodeId: "extra", Address: "127.0.0.1:1", Voter: true}); err == nil {
		t.Fatal("membership changed while prepared")
	}
	// Preparation remains a durable fence through a process restart.
	rollingWait(t, func() bool { s, err := nodes[2].status(); return err == nil && s.Prepared != nil })
	nodes[2].stop()
	nodes[2].refuseOld(t, old)
	nodes[2].start(t, candidate)
	finalize := &pb.ChangeUpgradeRequest{Action: "finalize", TransitionId: "feature", Target: target, ExpectedEpoch: uint64(active - 1)}
	for _, member := range nodes {
		rollingWait(t, func() bool {
			s, err := member.status()
			return err == nil && s.Prepared != nil && s.Prepared.TransitionId == prepare.TransitionId
		})
	}
	leader = rollingChange(t, nodes, finalize)
	for _, n := range nodes {
		rollingWait(t, func() bool {
			s, err := n.status()
			return err == nil && s.ActiveContract == target && s.Epoch == uint64(target-1)
		})
	}
	rollingWait(t, func() bool { leader = currentRollingLeader(nodes); return leader != nil })
	if _, err := leader.change(finalize); err != nil {
		t.Fatal("finalize response retry", err)
	}
	if err := leader.writeFeature(target); err != nil {
		t.Fatal("new contract write", err)
	}
	rollingVerifyOutbox(t, leader, target)
	rollingVerifyWatch(t, nodes, target)
	rollingVerifyAudience(t, nodes, target)
	nodes[2].stop()
	nodes[2].refuseOld(t, old)
	nodes[2].start(t, candidate)
	if target == 17 {
		rollingVerifyLocalOnly(t, nodes)
	}
	rollingVerifyWatch(t, nodes, target)
	rollingVerifyAudience(t, nodes, target)

}

func newRollingChildren(t *testing.T, old string) []*rollingChild {
	t.Helper()
	certDir, ca, caKey, caPath := newClusterCA(t)
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(certDir, "memory-key"), key[:], 0600); err != nil {
		t.Fatal(err)
	}
	nodes := make([]*rollingChild, 3)
	for i := range nodes {
		id := fmt.Sprintf("rolling-%d", i)
		cert, k, err := mtls.SignNodeCert(ca, caKey, mtls.SignOpts{NodeID: id, IPs: []net.IP{net.ParseIP("127.0.0.1")}, ValidFor: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		certPath := filepath.Join(certDir, id+".cert.pem")
		keyPath := filepath.Join(certDir, id+".key.pem")
		if err := mtls.WriteNodeFiles(certPath, keyPath, cert, k); err != nil {
			t.Fatal(err)
		}
		creds, err := mtls.LoadNodeCreds(caPath, certPath, keyPath)
		if err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(creds.ClientCreds()), grpc.WithUnaryInterceptor(grpcinterceptors.DataFormatClient()))
		if err != nil {
			t.Fatal(err)
		}
		c := &rollingChild{cfg: rollingConfig{ID: id, Addr: addr, Dir: t.TempDir(), CertDir: certDir, Bootstrap: i == 0}, conn: conn}
		nodes[i] = c
		t.Cleanup(func() { c.stop(); _ = conn.Close() })
		c.start(t, old)
	}

	return nodes
}

func (c *rollingChild) writeGroup() error {
	group := protowire.AppendTag(nil, 1, protowire.BytesType)
	group = protowire.AppendString(group, "rolling-team")
	group = protowire.AppendTag(group, 11, protowire.BytesType)
	group = protowire.AppendString(group, "user:test")
	entry, _ := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "rolling-team"})
	entry = protowire.AppendTag(entry, 54, protowire.BytesType)
	entry = protowire.AppendBytes(entry, group)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := pb.NewNodeServiceClient(c.conn).Propose(ctx, &pb.ProposeRequest{Entry: entry})
	return err
}

func (c *rollingChild) refuseOld(t *testing.T, binary string) {
	t.Helper()
	before, err := os.ReadFile(filepath.Join(c.cfg.Dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(c.cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-test.run=^TestRollingProcessHelper$", "-test.timeout=7s")
	cmd.Env = append(os.Environ(), "LOBSLAW_ROLLING_HELPER="+string(raw))
	output, err := cmd.CombinedOutput()
	if err == nil || ctx.Err() != nil || !strings.Contains(string(output), "contract") {
		t.Fatalf("older binary did not refuse persisted fence: %v %s", err, output)
	}
	after, err := os.ReadFile(filepath.Join(c.cfg.Dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("older binary mutated newer data")
	}
}

func snapshotCatchup(t *testing.T, leader, follower *rollingChild, old string) {
	t.Helper()
	// An old follower must install a newer producer's old-contract snapshot.
	before, err := leader.status()
	if err != nil {
		t.Fatal(err)
	}
	follower.stop()
	for i := range 30 {
		if err := leader.write(fmt.Sprintf("snapshot-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "test-snapshot"}); err != nil {
		t.Fatal(err)
	}
	follower.start(t, old)
	latest, err := leader.status()
	if err != nil {
		t.Fatal(err)
	}
	rollingWait(t, func() bool {
		s, err := follower.status()
		return err == nil && s.AppliedIndex >= latest.AppliedIndex && s.ActiveContract == before.ActiveContract
	})

}

// The baseline for this test already understands contract 2. Its lack of
// automatic readiness must still block the candidate; format support is not
// permission to take over a rollout.
func TestRollingAutomaticUpgrade(t *testing.T) {
	old := os.Getenv("LOBSLAW_AUTOMATIC_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_AUTOMATIC_BASELINE to the pre-automatic contract-2 memory test binary")
	}
	testRollingAutomaticContract(t, old, 1, 2)
}

func TestRollingAutomaticOutboxUpgrade(t *testing.T) {
	old := os.Getenv("LOBSLAW_OUTBOX_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_OUTBOX_BASELINE to the contract-2 memory test binary at 710748a")
	}
	testRollingAutomaticContract(t, old, 2, 3)
}

func TestRollingAutomaticWatchUpgrade(t *testing.T) {
	old := os.Getenv("LOBSLAW_WATCH_BASELINE")
	if old == "" {
		t.Skip("set LOBSLAW_WATCH_BASELINE to the contract-3 memory test binary at 19189b4")
	}
	testRollingAutomaticContract(t, old, 3, 4)
}

func testRollingAutomaticContract(t *testing.T, old string, active, target uint32) {
	t.Helper()
	candidate, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	nodes := newRollingChildren(t, old)
	leader := nodes[0]
	rollingWait(t, func() bool { s, e := leader.status(); return e == nil && s.LeaderAddress == leader.cfg.Addr })
	for _, n := range nodes[1:] {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := pb.NewNodeServiceClient(leader.conn).AddMember(ctx, &pb.AddMemberRequest{NodeId: n.cfg.ID, Address: n.cfg.Addr, Voter: true})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
	}
	rollingPrepareContract(t, nodes, active)
	nodes[1].stop()
	nodes[1].start(t, candidate)
	if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "transfer", TargetNodeId: nodes[1].cfg.ID}); err != nil {
		t.Fatal(err)
	}
	leader = nodes[1]
	rollingWait(t, func() bool { s, e := leader.status(); return e == nil && s.LeaderAddress == leader.cfg.Addr })
	if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "test-auto-step"}); err == nil {
		t.Fatal("old contract-2 members did not block automatic activation")
	}
	if err := leader.write("mixed-auto"); err != nil {
		t.Fatal(err)
	}
	nodes[0].stop()
	nodes[0].start(t, candidate)
	nodes[2].stop()
	if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "test-auto-step"}); err == nil {
		t.Fatal("offline member did not block automatic activation")
	}
	nodes[2].start(t, candidate)
	// A rollout can elect a different leader while followers restart. Force
	// another handoff so preparation cannot rely on the earlier leader.
	rollingWait(t, func() bool {
		leader = currentRollingLeader(nodes)
		if leader == nil {
			return false
		}
		target := nodes[0]
		if leader == target {
			target = nodes[1]
		}
		_, err := leader.change(&pb.ChangeUpgradeRequest{Action: "transfer", TargetNodeId: target.cfg.ID})
		return err == nil
	})
	var prepared *pb.UpgradeStatusResponse
	rollingWait(t, func() bool {
		leader = currentRollingLeader(nodes)
		if leader == nil {
			return false
		}
		prepared, err = leader.change(&pb.ChangeUpgradeRequest{Action: "test-auto-step"})
		if err != nil {
			t.Log("automatic prepare", err)
		}
		return err == nil
	})
	if prepared.ActiveContract != active || prepared.Prepared == nil {
		t.Fatal(prepared)
	}
	id := prepared.Prepared.TransitionId
	follower := nodes[2]
	if follower == leader {
		follower = nodes[0]
	}
	rollingWait(t, func() bool {
		s, e := follower.status()
		return e == nil && s.Prepared != nil && s.Prepared.TransitionId == id
	})
	if _, err := follower.change(&pb.ChangeUpgradeRequest{Action: "test-snapshot"}); err != nil {
		t.Fatal(err)
	}
	follower.stop()
	follower.start(t, candidate)
	rollingWait(t, func() bool {
		leader = currentRollingLeader(nodes)
		if leader == nil {
			return false
		}
		nextLeader := nodes[0]
		if leader == nextLeader {
			nextLeader = nodes[1]
		}
		if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "transfer", TargetNodeId: nextLeader.cfg.ID}); err != nil {
			return false
		}
		leader = nextLeader
		return true
	})
	rollingWait(t, func() bool { s, e := leader.status(); return e == nil && s.LeaderAddress == leader.cfg.Addr })
	rollingWait(t, func() bool {
		s, e := leader.change(&pb.ChangeUpgradeRequest{Action: "test-auto-step"})
		return e == nil && s.ActiveContract == target
	})
	for _, n := range nodes {
		rollingWait(t, func() bool {
			s, e := n.status()
			return e == nil && s.ActiveContract == target && s.Epoch == uint64(target-1)
		})
	}
	if err := leader.writeFeature(target); err != nil {
		t.Fatal(err)
	}
	rollingVerifyOutbox(t, leader, target)
	rollingVerifyWatch(t, nodes, target)
	rollingVerifyAudience(t, nodes, target)

}

type rollingEmbedder struct{}

func (rollingEmbedder) Embed(context.Context, string) ([]float32, error) { return []float32{1, 0}, nil }
func (rollingEmbedder) Model() string                                    { return "rolling-test" }

func (c *rollingChild) writeFeature(target uint32) error {
	switch target {
	case 17:
		return c.propose(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "rolling-local-only", Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: "rolling-local-only", WorkRestrictions: &pb.WorkRestrictions{LocalOnly: true}}}})
	case 16:
		return c.writeSessionAppend("rest:rolling-conditional", &pb.SessionRecord{})
	case 15:
		_, err := c.change(&pb.ChangeUpgradeRequest{Action: "restart-linked-task"})
		return err
	case 14:
		_, err := c.change(&pb.ChangeUpgradeRequest{Action: "write-review-history"})
		return err
	case 13:
		item := &pb.BotInboxItem{Id: "rolling-review", Recipient: "rolling-worker", Sender: "operator", RequestedBy: "user:test", Body: "pinned review", CorrelationId: memory.ReviewInboxPlanPrefix + "plan", Kind: pb.InboxKind_INBOX_KIND_TASK, Status: pb.InboxStatus_INBOX_STATUS_PENDING, CreatedAt: timestamppb.Now()}
		return c.propose(&pb.LogEntry{Op: pb.LogOp_LOG_OP_CLAIM, Id: "rolling-worker:rolling-review", ExpectedRevision: new(uint64), Payload: &pb.LogEntry_BotInbox{BotInbox: item}})
	case 12:
		_, err := c.change(&pb.ChangeUpgradeRequest{Action: "write-review-retirement-bound"})
		return err
	case 11:
		_, err := c.change(&pb.ChangeUpgradeRequest{Action: "write-review-state"})
		return err
	case 10:
		return c.propose(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "rolling-restrictions", Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: "rolling-restrictions", WorkRestrictions: &pb.WorkRestrictions{Flagged: true, Ceilings: []*pb.ToolCeiling{{Allow: []string{"read_file"}, Sender: "reader", Recipient: "worker"}}}}}})
	case 9:
		return c.propose(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "rolling-exposed-actions", Payload: &pb.LogEntry_Bot{Bot: &pb.BotRecord{Id: "rolling-exposed-actions", Owner: "user:test", Enabled: true, ExposedActions: "deny"}}})
	case 8:
		return c.propose(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "rolling-exposure", Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: "rolling-exposure", UntrustedExposure: true}}})
	case 7:
		return c.propose(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "rolling-provenance", Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: "rolling-provenance", ConnectorProvenance: pb.ConnectorProvenance_CONNECTOR_PROVENANCE_DERIVED}}})
	case 6:
		return c.propose(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "rolling-audience", Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: "rolling-audience", SharedConversation: new(true)}}})
	case 2:
		return c.writeGroup()
	case 3:
		return c.propose(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_EmbedOutboxUpdate{EmbedOutboxUpdate: &pb.EmbedOutboxUpdate{Backfill: true}}})
	case 5:
		zero := uint64(0)
		return c.propose(&pb.LogEntry{Op: pb.LogOp_LOG_OP_CLAIM, Id: "rolling-worker", ExpectedRevision: &zero, BotGroupLimit: 10, Payload: &pb.LogEntry_Bot{Bot: &pb.BotRecord{Id: "rolling-worker", Owner: "user:test", GroupId: "rolling-team", Enabled: true}}})
	}
	return c.propose(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "rolling-watch", Payload: &pb.LogEntry_Commitment{Commitment: &pb.AgentCommitment{Id: "rolling-watch", Status: "pending", HandlerRef: "agent:watch", Watch: &pb.WatchState{Digest: "d", Observation: "£212.00"}}}})
}

func (c *rollingChild) writeSessionAppend(id string, expected *pb.SessionRecord) error {
	return c.propose(&pb.LogEntry{
		Op: pb.LogOp_LOG_OP_PUT, Id: id,
		Payload: &pb.LogEntry_SessionAppend{SessionAppend: &pb.SessionAppendRecord{
			Session:         &pb.SessionRecord{Id: id, FirstSeq: 1, NextSeq: 2},
			Messages:        []*pb.SessionMessage{{SessionId: id, Seq: 1, Role: "user", Content: "before and after activation"}},
			ExpectedSession: expected,
		}},
	})
}

func (c *rollingChild) propose(entry *pb.LogEntry) error {
	raw, err := proto.Marshal(entry)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = pb.NewNodeServiceClient(c.conn).Propose(ctx, &pb.ProposeRequest{Entry: raw})
	return err
}

func (c *rollingChild) writeEpisodic(id string) error {
	return c.propose(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: id, Payload: &pb.LogEntry_EpisodicRecord{EpisodicRecord: &pb.EpisodicRecord{Id: id, Event: "Leeds", Owner: "user:test", Retention: pb.Retention_RETENTION_LONG_TERM}}})
}

func rollingActivate(t *testing.T, nodes []*rollingChild, target uint32) {
	t.Helper()
	for _, action := range []string{"prepare", "finalize"} {
		rollingWait(t, func() bool {
			leader := currentRollingLeader(nodes)
			if leader == nil {
				return false
			}
			_, err := leader.change(&pb.ChangeUpgradeRequest{Action: action, TransitionId: fmt.Sprintf("baseline-%d", target), Target: target, ExpectedEpoch: uint64(target - 2)})
			return err == nil
		})
	}
	for _, n := range nodes {
		rollingWait(t, func() bool { status, err := n.status(); return err == nil && status.ActiveContract == target })
	}
}

func rollingFeatureBeforeActivation(t *testing.T, leader *rollingChild, target uint32) {
	t.Helper()
	if target == 17 {
		// Restrictions without local_only still store at 16.
		if err := leader.propose(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "rolling-restrictions-pre", Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: "rolling-restrictions-pre", WorkRestrictions: &pb.WorkRestrictions{Flagged: true}}}}); err != nil {
			t.Fatal("restriction-bearing record refused before activation", err)
		}
		if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "test-restrictions-pre"}); err != nil {
			t.Fatal("pre-activation restrictions not readable from leader", err)
		}
		if err := leader.writeFeature(target); err == nil || (!strings.Contains(err.Error(), "local-only work requires active data contract 17") && !strings.Contains(err.Error(), "local-only work requires a newer active data contract")) {
			t.Fatal("local-only work was not gated below contract 17", err)
		}
		return
	}
	if target == 16 {
		if err := leader.writeSessionAppend("rest:rolling-legacy", nil); err != nil {
			t.Fatal("old-format append refused by a new leader before activation", err)
		}
		if err := leader.writeFeature(target); err == nil || !strings.Contains(err.Error(), "conditional session writes require active data contract 16") {
			t.Fatal("conditional session append was not gated below contract 16", err)
		}
		return
	}
	if target == 15 {
		if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "seed-task-restart"}); err != nil {
			t.Fatal("seed pre-upgrade uncertain work", err)
		}
		if err := leader.writeFeature(target); err == nil || !strings.Contains(err.Error(), "requires active data contract 15") {
			t.Fatal("owner restart was not gated below contract 15", err)
		}
		err := leader.propose(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_TaskRestart{TaskRestart: &pb.TaskRestart{}}})
		if err == nil || !strings.Contains(err.Error(), "requires active data contract 15") {
			t.Fatal("restart command was not gated below contract 15", err)
		}
		return
	}
	if target == 14 {
		if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "write-review-history-before"}); err != nil {
			t.Fatal("history-bearing writes below 14 behaved differently from contract 13", err)
		}
		if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "test-review-history-unindexed"}); err != nil {
			t.Fatal("history written before activation", err)
		}
		return
	}
	if target == 12 {
		if _, err := leader.changeWithin(&pb.ChangeUpgradeRequest{Action: "write-review-retirements"}, rollingRetirementTimeout); err != nil {
			t.Fatal("retirements over the bound refused before activation", err)
		}
		if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "test-review-retirements-uncounted"}); err != nil {
			t.Fatal("retirements counted before activation", err)
		}
		return
	}
	if feature, ok := map[uint32]string{
		7: "connector-provenance", 8: "untrusted-exposure", 9: "exposed-actions", 10: "work-restrictions",
	}[target]; ok {
		if err := leader.writeFeature(target); err != nil {
			t.Fatalf("%s write refused before activation: %v", feature, err)
		}
		if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "test-" + feature + "-omitted"}); err != nil {
			t.Fatalf("%s retained before activation: %v", feature, err)
		}
		return
	}
	if err := leader.writeFeature(target); target == 6 {
		if err != nil {
			t.Fatal("audience-bearing write refused before activation", err)
		}
		if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "test-work-audience-omitted"}); err != nil {
			t.Fatal("audience was not omitted before activation", err)
		}
	} else if err == nil {
		t.Fatal("new-only record accepted before activation")
	}
}

// rollingPrepareContract walks the baseline cluster up to active, leaving a memory for the outbox to recover.
func rollingPrepareContract(t *testing.T, nodes []*rollingChild, active uint32) {
	t.Helper()
	for target := uint32(2); target <= active; target++ {
		rollingActivate(t, nodes, target)
		if target == 2 {
			if err := currentRollingLeader(nodes).writeEpisodic("before-outbox"); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func rollingVerifyOutbox(t *testing.T, leader *rollingChild, target uint32) {
	t.Helper()
	if target != 3 {
		return
	}
	if err := leader.writeEpisodic("after-outbox"); err != nil {
		t.Fatal(err)
	}
	if _, err := leader.change(&pb.ChangeUpgradeRequest{Action: "test-drain-outbox"}); err != nil {
		t.Fatal("activated outbox behaviour", err)
	}
}

func rollingVerifyWatch(t *testing.T, nodes []*rollingChild, target uint32) {
	t.Helper()
	if target != 4 {
		return
	}
	for _, node := range nodes {
		rollingWait(t, func() bool {
			_, err := node.change(&pb.ChangeUpgradeRequest{Action: "test-watch-state"})
			return err == nil
		})
	}
}

func rollingVerifyAudience(t *testing.T, nodes []*rollingChild, target uint32) {
	t.Helper()
	if target != 6 && target != 7 && target != 8 && target != 9 && target != 10 && target != 11 && target != 12 && target != 13 && target != 14 && target != 15 {
		return
	}
	action := "test-work-audience"
	if target == 15 {
		action = "test-task-restart"
	}
	if target == 14 {
		action = "test-review-history"
	}
	if target == 13 {
		action = "test-review-inbox-admission"
	}
	if target == 12 {
		action = "test-review-retirements"
	}
	if target == 11 {
		action = "test-review-state"
	}
	if target == 10 {
		action = "test-work-restrictions"
	}
	if target == 9 {
		action = "test-exposed-actions"
	}
	if target == 8 {
		action = "test-untrusted-exposure"
	}
	if target == 7 {
		action = "test-connector-provenance"
	}
	for _, node := range nodes {
		rollingWait(t, func() bool {
			_, err := node.change(&pb.ChangeUpgradeRequest{Action: action})
			return err == nil
		})
	}
}

func (s *rollingRPC) verifyWorkRestrictions(omitted bool) (*pb.ChangeUpgradeResponse, error) {
	raw, err := s.store.Get(memory.BucketScheduledTasks, "rolling-restrictions")
	if err != nil {
		return nil, err
	}
	var rec pb.ScheduledTaskRecord
	if err := proto.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	if omitted {
		if rec.WorkRestrictions != nil {
			return nil, errors.New("restrictions persisted before activation")
		}
	} else if !rec.GetWorkRestrictions().GetFlagged() || len(rec.GetWorkRestrictions().GetCeilings()) != 1 || rec.WorkRestrictions.Ceilings[0].Sender != "reader" {
		return nil, errors.New("work restrictions lost across rollout")
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

// rollingVerifyLocalOnly reads the local-only record back on every member,
// including the one just restarted.
func rollingVerifyLocalOnly(t *testing.T, nodes []*rollingChild) {
	t.Helper()
	for _, n := range nodes {
		rollingWait(t, func() bool {
			_, err := n.change(&pb.ChangeUpgradeRequest{Action: "test-local-only"})
			return err == nil
		})
	}
}

func (s *rollingRPC) verifyLocalOnly() (*pb.ChangeUpgradeResponse, error) {
	raw, err := s.store.Get(memory.BucketScheduledTasks, "rolling-local-only")
	if err != nil {
		return nil, err
	}
	var rec pb.ScheduledTaskRecord
	if err := proto.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	if !rec.GetWorkRestrictions().GetLocalOnly() {
		return nil, errors.New("local-only work bit lost across rollout")
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

func (s *rollingRPC) verifyRestrictionsPre() (*pb.ChangeUpgradeResponse, error) {
	raw, err := s.store.Get(memory.BucketScheduledTasks, "rolling-restrictions-pre")
	if err != nil {
		return nil, err
	}
	var rec pb.ScheduledTaskRecord
	if err := proto.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	if !rec.GetWorkRestrictions().GetFlagged() {
		return nil, errors.New("pre-activation restrictions lost across rollout")
	}
	if rec.GetWorkRestrictions().GetLocalOnly() {
		return nil, errors.New("local-only bit present before contract 17 activation")
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

// TestRollingReadiness exercises the real leader status RPC used by follower probes.
func TestRollingReadiness(t *testing.T) {
	candidate, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	nodes := newRollingChildren(t, candidate)
	leader := nodes[0]
	rollingWait(t, func() bool { return currentRollingLeader(nodes) == leader })
	for _, n := range nodes[1:] {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		_, err := pb.NewNodeServiceClient(leader.conn).AddMember(ctx, &pb.AddMemberRequest{NodeId: n.cfg.ID, Address: n.cfg.Addr, Voter: true})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := leader.write("readiness"); err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		rollingWait(t, func() bool {
			_, err := n.change(&pb.ChangeUpgradeRequest{Action: "test-member-ready"})
			return err == nil
		})
	}
}

var rollingReviewTime = time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)

func rollingReviewKey() memory.ReviewKey {
	return memory.ReviewKey{Owner: "user:test", BotID: "rolling-reviewer", Repository: "acme/widgets", PRNumber: 7, HeadSHA: strings.Repeat("a", 40), BaseSHA: strings.Repeat("b", 40), ProfileSkill: "pr-review", ProfileVersion: "1.0.0"}
}

func (s *rollingRPC) writeReviewState() (*pb.ChangeUpgradeResponse, error) {
	reviews := memory.NewReviewStateStore(s.node, s.store, memory.WithReviewClock(func() time.Time { return rollingReviewTime }))
	k := rollingReviewKey()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := reviews.Observe(ctx, &pb.ReviewObservation{Owner: k.Owner, BotId: k.BotID, Repository: k.Repository, PrNumber: k.PRNumber, HeadSha: k.HeadSHA, BaseSha: k.BaseSHA, ProfileSkill: k.ProfileSkill, ProfileVersion: k.ProfileVersion, ResponsibilityRevision: 1}); err != nil {
		return nil, err
	}
	receipt := &pb.ReviewReceipt{Owner: k.Owner, BotId: k.BotID, Repository: k.Repository, PrNumber: k.PRNumber, HeadSha: k.HeadSHA, BaseSha: k.BaseSHA, ProfileSkill: k.ProfileSkill, ProfileVersion: k.ProfileVersion, ResponsibilityRevision: 1, SliceId: "s1", Perspective: "correctness", Status: pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL, MissingPaths: []string{"rules.md"}, CreatedAt: timestamppb.New(rollingReviewTime)}
	if _, err := reviews.PutReceipt(ctx, receipt); err != nil {
		return nil, err
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

func (s *rollingRPC) verifyReviewState() (*pb.ChangeUpgradeResponse, error) {
	reviews := memory.NewReviewStateStore(s.node, s.store)
	k := rollingReviewKey()
	obs, err := reviews.GetObservation(context.Background(), k)
	if err != nil {
		return nil, err
	}
	if !obs.FirstSeenAt.AsTime().Equal(rollingReviewTime) {
		return nil, fmt.Errorf("first seen changed: %v", obs.FirstSeenAt.AsTime())
	}
	for receipt, err := range reviews.Receipts(context.Background(), k) {
		if err != nil {
			return nil, err
		}
		if receipt.SliceId != "s1" || receipt.Status != pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL {
			return nil, fmt.Errorf("receipt changed: %v", receipt)
		}
		return &pb.ChangeUpgradeResponse{}, nil
	}
	return nil, errors.New("receipt lost across rollout")
}

const rollingRetirementOwner = "user:test"

// rollingRetirementTimeout covers a few thousand replicated proposals through the control RPC.
const rollingRetirementTimeout = 3 * time.Minute

// rollingRetirementsBeforeActivation is how many IDs the owner retires under contract 11, past the bound.
const rollingRetirementsBeforeActivation = memory.MaxReviewRetiredPerOwner + 2

func rollingResponsibility(id, owner string) *pb.ReviewResponsibility {
	return &pb.ReviewResponsibility{Id: id, Owner: owner, BotId: "rolling-reviewer", Repositories: []string{"acme/widgets"}, ProfileSkill: "pr-review", ProfileVersion: "1.0.0", Mode: pb.ReviewMode_REVIEW_MODE_SHADOW}
}

// writeReviewRetirements retires past the bound and leaves one live responsibility, all under contract 11.
func (s *rollingRPC) writeReviewRetirements() (*pb.ChangeUpgradeResponse, error) {
	reviews := memory.NewReviewStateStore(s.node, s.store)
	ctx, cancel := context.WithTimeout(context.Background(), rollingRetirementTimeout)
	defer cancel()
	for i := range rollingRetirementsBeforeActivation {
		saved, err := reviews.SaveResponsibility(ctx, rollingResponsibility(fmt.Sprintf("retire-%d", i), rollingRetirementOwner))
		if err != nil {
			return nil, fmt.Errorf("create %d: %w", i, err)
		}
		if err := reviews.DeleteResponsibility(ctx, rollingRetirementOwner, saved.BotId, saved.Id, saved.Revision); err != nil {
			return nil, fmt.Errorf("retire %d: %w", i, err)
		}
	}
	if _, err := reviews.SaveResponsibility(ctx, rollingResponsibility("rolling-live", rollingRetirementOwner)); err != nil {
		return nil, err
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

// writeReviewRetirementBound checks the bound after activation: create refused, other owners free, delete allowed.
func (s *rollingRPC) writeReviewRetirementBound() (*pb.ChangeUpgradeResponse, error) {
	reviews := memory.NewReviewStateStore(s.node, s.store)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := reviews.SaveResponsibility(ctx, rollingResponsibility("rolling-over", rollingRetirementOwner)); !errors.Is(err, memory.ErrReviewInvalid) || !strings.Contains(err.Error(), "retirement limit") {
		return nil, fmt.Errorf("create over the bound: %v", err)
	}
	if _, err := reviews.SaveResponsibility(ctx, rollingResponsibility("rolling-other", "user:other")); err != nil {
		return nil, fmt.Errorf("another owner: %w", err)
	}
	live, err := reviews.GetResponsibility(ctx, rollingRetirementOwner, "rolling-reviewer", "rolling-live")
	if err != nil {
		return nil, err
	}
	if err := reviews.DeleteResponsibility(ctx, rollingRetirementOwner, live.BotId, live.Id, live.Revision); err != nil {
		return nil, fmt.Errorf("delete over the bound: %w", err)
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

// verifyReviewRetirements reads this member's count: none before activation, the backfilled and later retirements after.
func (s *rollingRPC) verifyReviewRetirements(uncounted bool) (*pb.ChangeUpgradeResponse, error) {
	reviews := memory.NewReviewStateStore(s.node, s.store)
	got, err := reviews.RetiredResponsibilities(context.Background(), rollingRetirementOwner)
	if err != nil {
		return nil, err
	}
	want := uint64(rollingRetirementsBeforeActivation + 1)
	if uncounted {
		want = 0
	}
	if got != want {
		return nil, fmt.Errorf("retired count = %d, want %d", got, want)
	}
	if uncounted {
		if _, err := s.store.Get(memory.BucketReviewRetiredCounts, "x"); err == nil || memory.IsNotFound(err) {
			return nil, fmt.Errorf("counts bucket exists before activation: %v", err)
		}
		return &pb.ChangeUpgradeResponse{}, nil
	}
	if n, err := reviews.RetiredResponsibilities(context.Background(), "user:other"); err != nil || n != 0 {
		return nil, fmt.Errorf("other owner count = %d, %v", n, err)
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

const rollingHistoryResponsibility = "rolling-history"

func rollingHeadMarker(head string, at time.Time) *pb.ReviewReceipt {
	k := rollingReviewKey()
	k.HeadSHA = head
	return &pb.ReviewReceipt{
		Owner: k.Owner, BotId: k.BotID, Repository: k.Repository, PrNumber: k.PRNumber, HeadSha: k.HeadSHA, BaseSha: k.BaseSHA,
		ProfileSkill: k.ProfileSkill, ProfileVersion: k.ProfileVersion, ResponsibilityRevision: 1, SliceId: "head-complete", Perspective: "head",
		Status: pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE, CoveredPaths: []string{"slice-a"}, RecheckHeadSha: k.HeadSHA, RecheckBaseSha: k.BaseSHA,
		CreatedAt: timestamppb.New(at),
	}
}

// rollingModeSwitch saves the responsibility into mode, recorded by the owner at the given time.
func rollingModeSwitch(ctx context.Context, reviews *memory.ReviewStateStore, rec *pb.ReviewResponsibility, mode pb.ReviewMode, at time.Time, reason string) (*pb.ReviewResponsibility, error) {
	next := proto.Clone(rec).(*pb.ReviewResponsibility)
	next.Mode, next.ModeChangedBy, next.ModeChangedAt, next.ModeReason = mode, rollingRetirementOwner, timestamppb.New(at), reason
	return reviews.SaveResponsibility(ctx, next)
}

func rollingPostIntent(rec *pb.ReviewResponsibility, at time.Time) *pb.ReviewPostIntent {
	k := rollingReviewKey()
	return &pb.ReviewPostIntent{
		Owner: rec.Owner, BotId: rec.BotId, Repository: k.Repository, PrNumber: k.PRNumber, HeadSha: k.HeadSHA, BaseSha: k.BaseSHA,
		ProfileSkill: rec.ProfileSkill, ProfileVersion: rec.ProfileVersion, ResponsibilityId: rec.Id, ResponsibilityRevision: rec.Revision,
		State: pb.ReviewPostState_REVIEW_POST_STATE_PENDING, CreatedAt: timestamppb.New(at),
	}
}

// writeReviewHistoryBefore writes what a cutover and a completed head leave behind under contract 13, and checks a post intent is refused.
func (s *rollingRPC) writeReviewHistoryBefore() (*pb.ChangeUpgradeResponse, error) {
	reviews := memory.NewReviewStateStore(s.node, s.store, memory.WithReviewClock(func() time.Time { return rollingReviewTime }))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rec, err := reviews.SaveResponsibility(ctx, rollingResponsibility(rollingHistoryResponsibility, rollingRetirementOwner))
	if err != nil {
		return nil, err
	}
	if rec, err = rollingModeSwitch(ctx, reviews, rec, pb.ReviewMode_REVIEW_MODE_ACTIVE, rollingReviewTime, "rolling cutover"); err != nil {
		return nil, err
	}
	if _, err := reviews.PutReceipt(ctx, rollingHeadMarker(rollingReviewKey().HeadSHA, rollingReviewTime)); err != nil {
		return nil, err
	}
	if _, err := reviews.PutPostIntent(ctx, rollingPostIntent(rec, rollingReviewTime)); err == nil || !strings.Contains(err.Error(), "requires active data contract 14") {
		return nil, fmt.Errorf("post intent before activation: %v", err)
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

// writeReviewHistory writes after activation: another head, a rollback and a second cutover, and one posted intent.
func (s *rollingRPC) writeReviewHistory() (*pb.ChangeUpgradeResponse, error) {
	reviews := memory.NewReviewStateStore(s.node, s.store, memory.WithReviewClock(func() time.Time { return rollingReviewTime.Add(3 * time.Hour) }))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := reviews.PutReceipt(ctx, rollingHeadMarker(strings.Repeat("c", 40), rollingReviewTime.Add(time.Minute))); err != nil {
		return nil, err
	}
	rec, err := reviews.GetResponsibility(ctx, rollingRetirementOwner, "rolling-reviewer", rollingHistoryResponsibility)
	if err != nil {
		return nil, err
	}
	if rec, err = rollingModeSwitch(ctx, reviews, rec, pb.ReviewMode_REVIEW_MODE_SHADOW, rollingReviewTime.Add(time.Hour), "rolling rollback"); err != nil {
		return nil, err
	}
	if rec, err = rollingModeSwitch(ctx, reviews, rec, pb.ReviewMode_REVIEW_MODE_ACTIVE, rollingReviewTime.Add(2*time.Hour), "rolling recutover"); err != nil {
		return nil, err
	}
	intent, err := reviews.PutPostIntent(ctx, rollingPostIntent(rec, rollingReviewTime.Add(3*time.Hour)))
	if err != nil {
		return nil, err
	}
	if _, err := reviews.MarkPosted(ctx, intent.Owner, intent.BotId, memory.ReviewPostKeyOf(intent), 4242); err != nil {
		return nil, err
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

// verifyReviewHistory reads this member's history: none and no buckets before activation, the backfilled and later entries after.
func (s *rollingRPC) verifyReviewHistory(unindexed bool) (*pb.ChangeUpgradeResponse, error) {
	reviews := memory.NewReviewStateStore(s.node, s.store)
	ctx := context.Background()
	var heads []*pb.ReviewHeadEntry
	for h, err := range reviews.PRHeads(ctx, rollingRetirementOwner, "rolling-reviewer", "acme/widgets", 7) {
		if err != nil {
			return nil, err
		}
		heads = append(heads, h)
	}
	var changes []*pb.ReviewModeChange
	for c, err := range reviews.ModeHistory(ctx, rollingRetirementOwner, "rolling-reviewer", rollingHistoryResponsibility) {
		if err != nil {
			return nil, err
		}
		changes = append(changes, c)
	}
	if unindexed {
		if len(heads) != 0 || len(changes) != 0 {
			return nil, fmt.Errorf("history before activation: %d heads, %d changes", len(heads), len(changes))
		}
		for _, bucket := range []string{memory.BucketReviewPRHeads, memory.BucketReviewModeHistory, memory.BucketReviewPosts} {
			if _, err := s.store.Get(bucket, "x"); err == nil || memory.IsNotFound(err) {
				return nil, fmt.Errorf("%s exists before activation: %v", bucket, err)
			}
		}
		return &pb.ChangeUpgradeResponse{}, nil
	}
	if len(heads) != 2 || heads[0].HeadSha != strings.Repeat("c", 40) || heads[1].HeadSha != rollingReviewKey().HeadSHA {
		return nil, fmt.Errorf("heads = %v", heads)
	}
	if len(changes) != 3 || changes[0].Sequence != 3 || changes[1].Sequence != 2 || changes[2].Sequence != 1 ||
		changes[2].Reason != "rolling cutover" || changes[2].From != pb.ReviewMode_REVIEW_MODE_SHADOW || changes[2].To != pb.ReviewMode_REVIEW_MODE_ACTIVE ||
		changes[1].To != pb.ReviewMode_REVIEW_MODE_SHADOW || changes[0].To != pb.ReviewMode_REVIEW_MODE_ACTIVE {
		return nil, fmt.Errorf("mode history = %v", changes)
	}
	k := rollingReviewKey()
	intent, err := reviews.PostIntent(ctx, rollingRetirementOwner, "rolling-reviewer", memory.ReviewPostKey{
		ResponsibilityID: rollingHistoryResponsibility, Repository: k.Repository, PRNumber: k.PRNumber, HeadSHA: k.HeadSHA, BaseSHA: k.BaseSHA, ProfileVersion: k.ProfileVersion,
	})
	if err != nil {
		return nil, err
	}
	if intent.State != pb.ReviewPostState_REVIEW_POST_STATE_POSTED || intent.GithubReviewId != 4242 {
		return nil, fmt.Errorf("intent = %v", intent)
	}
	return &pb.ChangeUpgradeResponse{}, nil
}

const rollingRestartBot = "rolling-restart-worker"
const rollingRestartOwner = "user:test"

func (s *rollingRPC) seedTaskRestart() (*pb.ChangeUpgradeResponse, error) {
	ctx := context.Background()
	bots := memory.NewBotService(s.node, s.store)
	if _, err := bots.Put(ctx, &pb.BotRecord{Id: rollingRestartBot, Owner: rollingRestartOwner, Enabled: true}, 0); err != nil {
		return nil, err
	}
	tasks, err := memory.NewTaskApprovalStore(s.node, s.store)
	if err != nil {
		return nil, err
	}
	created, err := tasks.CreateTaskApproval(ctx, &pb.CreateTaskApprovalRequest{
		Owner: rollingRestartOwner, Actor: "bot:" + rollingRestartBot,
		Inbox: &pb.BotInboxItem{Recipient: rollingRestartBot, Sender: "operator", Kind: pb.InboxKind_INBOX_KIND_TASK,
			Body: "Read the assignment.", TaskClaims: &pb.Claims{UserId: "test"}, SharedConversation: new(false),
			CorrelationId: memory.ReviewInboxPlanPrefix + "plan"},
	})
	if err != nil {
		return nil, err
	}
	r := created.Record
	_, err = tasks.FinishTaskApproval(ctx, &pb.FinishTaskApprovalRequest{
		Id: r.Id, Owner: r.Owner, Actor: r.Actor, Revision: r.Revision, ClaimToken: r.ClaimedBy, OutcomeUnknown: true,
		Receipts: []*pb.TurnToolInvocation{{CallId: "read", ToolName: "github_file", ExecutionStatus: "executed"}},
	})
	if err != nil {
		return nil, err
	}
	inbox := memory.NewInboxService(s.node, s.store, 0)
	_, err = inbox.Resolve(ctx, rollingRestartBot, created.Inbox.Id, memory.InboxOutcome{ClaimRevision: created.Inbox.Revision, Err: errors.New("uncertain")})
	return &pb.ChangeUpgradeResponse{}, err
}

func (s *rollingRPC) rollingRestartRecords(restarted bool) (*memory.TaskApprovalStore, *pb.TaskApprovalRecord, error) {
	ctx := context.Background()
	items, err := memory.NewInboxService(s.node, s.store, 0).List(ctx, rollingRestartBot, memory.InboxFilter{})
	if err != nil || len(items) != 1 || items[0].GetTaskId() == "" {
		return nil, nil, fmt.Errorf("expected one linked inbox item: %v, %w", items, err)
	}
	tasks, err := memory.NewTaskApprovalStore(s.node, s.store)
	if err != nil {
		return nil, nil, err
	}
	response, err := tasks.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: items[0].TaskId, Owner: rollingRestartOwner})
	if err != nil {
		return nil, nil, err
	}
	task := response.Record
	if restarted {
		if items[0].Status != pb.InboxStatus_INBOX_STATUS_PENDING || task.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_READY ||
			len(task.Restarts) != 1 || len(task.Restarts[0].Receipts) != 1 || task.Restarts[0].Receipts[0].CallId != "read" {
			return nil, nil, fmt.Errorf("restarted state not replicated: %v, %v", items[0], task)
		}
	} else if items[0].Status != pb.InboxStatus_INBOX_STATUS_FAILED || task.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN {
		return nil, nil, fmt.Errorf("legacy failure not replicated: %v, %v", items[0], task)
	}
	return tasks, task, nil
}

func (s *rollingRPC) restartLinkedTask() (*pb.ChangeUpgradeResponse, error) {
	tasks, task, err := s.rollingRestartRecords(false)
	if err != nil {
		return nil, err
	}
	_, err = tasks.RestartTaskApproval(context.Background(), &pb.RestartTaskApprovalRequest{
		Id: task.Id, Owner: task.Owner, Revision: task.Revision, AcknowledgeDuplicateRisk: true,
	})
	return &pb.ChangeUpgradeResponse{}, err
}
