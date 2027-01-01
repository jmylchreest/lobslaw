package node

import (
	"context"
	"slices"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// All operations use the leader, including grant reads: a stale follower must
// not authorise execution after cancellation. Never retry an ambiguous write.
type taskApprovalServer struct {
	n     *Node
	store *memory.TaskApprovalStore
}

func (n *Node) wireTaskApprovals() error {
	store, err := memory.NewTaskApprovalStore(n.raft, n.store)
	if err != nil {
		return err
	}
	timeouts := n.cfg.ComputeTeams.WithDefaults()
	store.SetTeamExecutionTTL(2 * max(timeouts.AskTimeout, timeouts.WorkTimeout))
	n.taskApprovals = &taskApprovalServer{n: n, store: store}
	pb.RegisterTaskApprovalServiceServer(n.server, n.taskApprovals)
	return nil
}
func (s *taskApprovalServer) backend(ctx context.Context) (pb.TaskApprovalServiceClient, func(), error) {
	if s.n.raft != nil && s.n.raft.IsLeader() {
		if err := s.n.raft.Raft.VerifyLeader().Error(); err != nil {
			return nil, nil, status.Error(codes.Unavailable, "task approval leader unavailable")
		}
		return nil, func() {}, nil
	}
	var addresses []string
	if s.n.raft != nil {
		if addr := string(s.n.raft.LeaderAddress()); addr != "" {
			addresses = append(addresses, addr)
		}
	}
	if s.n.registry != nil {
		for _, p := range s.n.registry.List() {
			if string(p.ID) != s.n.cfg.NodeID && (slices.Contains(p.Functions, types.FunctionMemory) || slices.Contains(p.Functions, types.FunctionPolicy)) {
				addresses = append(addresses, p.Address)
			}
		}
	}
	addresses = append(addresses, s.n.cfg.SeedNodes...)
	for _, addr := range addresses {
		conn, err := s.n.dialer()(ctx, addr)
		if err == nil {
			return pb.NewTaskApprovalServiceClient(conn), func() { _ = conn.Close() }, nil
		}
	}
	return nil, nil, status.Error(codes.Unavailable, "no reachable task approval leader")
}

// forwardTaskApproval forwards once to the leader or runs locally; backend is a parameter so tests need no cluster.
func forwardTaskApproval[Q, R any](ctx context.Context, backend func(context.Context) (pb.TaskApprovalServiceClient, func(), error), q Q,
	local func(context.Context, Q) (R, error),
	remote func(pb.TaskApprovalServiceClient, context.Context, Q, ...grpc.CallOption) (R, error)) (R, error) {
	ctx, cancel := context.WithTimeout(ctx, taskApprovalRPCTimeout)
	defer cancel()
	client, closeConn, err := backend(ctx)
	if err != nil {
		var zero R
		return zero, err
	}
	defer closeConn()
	if client != nil {
		if len(metadata.ValueFromIncomingContext(ctx, "task-approval-forwarded")) > 0 {
			var zero R
			return zero, status.Error(codes.Unavailable, "task approval leader changed; refresh")
		}
		ctx = metadata.AppendToOutgoingContext(ctx, "task-approval-forwarded", "1")
		return remote(client, ctx, q, grpc.MaxCallRecvMsgSize(types.MaxTaskApprovalResponseBytes))
	}
	return local(ctx, q)
}

func (s *taskApprovalServer) CreateTaskApproval(ctx context.Context, q *pb.CreateTaskApprovalRequest) (*pb.CreateTaskApprovalResponse, error) {
	return forwardTaskApproval(ctx, s.backend, q, s.store.CreateTaskApproval, pb.TaskApprovalServiceClient.CreateTaskApproval)
}

func (s *taskApprovalServer) PauseTaskApproval(ctx context.Context, q *pb.PauseTaskApprovalRequest) (*pb.PauseTaskApprovalResponse, error) {
	out, err := forwardTaskApproval(ctx, s.backend, q, s.store.PauseTaskApproval, pb.TaskApprovalServiceClient.PauseTaskApproval)
	if err == nil && s.n.telegramHandler != nil {
		s.n.telegramHandler.WakeTaskDecisions()
	}
	return out, err
}

func (s *taskApprovalServer) GetTaskApproval(ctx context.Context, q *pb.GetTaskApprovalRequest) (*pb.GetTaskApprovalResponse, error) {
	return forwardTaskApproval(ctx, s.backend, q, s.store.GetTaskApproval, pb.TaskApprovalServiceClient.GetTaskApproval)
}

func (s *taskApprovalServer) ListTaskApproval(ctx context.Context, q *pb.ListTaskApprovalRequest) (*pb.ListTaskApprovalResponse, error) {
	return forwardTaskApproval(ctx, s.backend, q, s.store.ListTaskApproval, pb.TaskApprovalServiceClient.ListTaskApproval)
}

func (s *taskApprovalServer) DecideTaskApproval(ctx context.Context, q *pb.DecideTaskApprovalRequest) (*pb.DecideTaskApprovalResponse, error) {
	out, err := forwardTaskApproval(ctx, s.backend, q, s.store.DecideTaskApproval, pb.TaskApprovalServiceClient.DecideTaskApproval)
	if err == nil && s.n.telegramHandler != nil {
		s.n.telegramHandler.WakeTaskDecisions()
	}
	return out, err
}

func (s *taskApprovalServer) ClaimTaskApproval(ctx context.Context, q *pb.ClaimTaskApprovalRequest) (*pb.ClaimTaskApprovalResponse, error) {
	return forwardTaskApproval(ctx, s.backend, q, s.store.ClaimTaskApproval, pb.TaskApprovalServiceClient.ClaimTaskApproval)
}

func (s *taskApprovalServer) FinishTaskApproval(ctx context.Context, q *pb.FinishTaskApprovalRequest) (*pb.FinishTaskApprovalResponse, error) {
	return forwardTaskApproval(ctx, s.backend, q, s.store.FinishTaskApproval, pb.TaskApprovalServiceClient.FinishTaskApproval)
}

func (s *taskApprovalServer) CancelTaskApproval(ctx context.Context, q *pb.CancelTaskApprovalRequest) (*pb.CancelTaskApprovalResponse, error) {
	out, err := forwardTaskApproval(ctx, s.backend, q, s.store.CancelTaskApproval, pb.TaskApprovalServiceClient.CancelTaskApproval)
	if err == nil && s.n.telegramHandler != nil {
		s.n.telegramHandler.WakeTaskDecisions()
	}
	return out, err
}

func (s *taskApprovalServer) RecoverTaskApproval(ctx context.Context, q *pb.RecoverTaskApprovalRequest) (*pb.RecoverTaskApprovalResponse, error) {
	out, err := forwardTaskApproval(ctx, s.backend, q, s.store.RecoverTaskApproval, pb.TaskApprovalServiceClient.RecoverTaskApproval)
	if err == nil && s.n.telegramHandler != nil {
		s.n.telegramHandler.WakeTaskDecisions()
	}
	return out, err
}

func (s *taskApprovalServer) RestartTaskApproval(ctx context.Context, q *pb.RestartTaskApprovalRequest) (*pb.RestartTaskApprovalResponse, error) {
	return forwardTaskApproval(ctx, s.backend, q, s.store.RestartTaskApproval, pb.TaskApprovalServiceClient.RestartTaskApproval)
}

func (s *taskApprovalServer) CheckGrantTaskApproval(ctx context.Context, q *pb.CheckGrantTaskApprovalRequest) (*pb.CheckGrantTaskApprovalResponse, error) {
	return forwardTaskApproval(ctx, s.backend, q, s.store.CheckGrantTaskApproval, pb.TaskApprovalServiceClient.CheckGrantTaskApproval)
}

func (n *Node) taskApprovalAPI() *taskApprovalServer {
	if n.taskApprovals != nil {
		return n.taskApprovals
	}
	return &taskApprovalServer{n: n}
}
