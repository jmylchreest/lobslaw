package node

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// fakeTaskApprovalClient is only handed to the remote func; calling a method would panic.
type fakeTaskApprovalClient struct{ pb.TaskApprovalServiceClient }

func TestForwardTaskApproval(t *testing.T) {
	t.Parallel()

	req := &pb.CreateTaskApprovalRequest{Owner: "user:alice"}
	remoteErr := status.Error(codes.Unavailable, "remote failure")
	localReply := func(_ context.Context, _ *pb.CreateTaskApprovalRequest) (*pb.CreateTaskApprovalResponse, error) {
		return &pb.CreateTaskApprovalResponse{Record: &pb.TaskApprovalRecord{Id: "local-id"}}, nil
	}

	t.Run("leader path runs locally", func(t *testing.T) {
		t.Parallel()
		var localCalls, remoteCalls int
		var sawMarker bool
		got, err := forwardTaskApproval(t.Context(), func(context.Context) (pb.TaskApprovalServiceClient, func(), error) {
			return nil, func() {}, nil
		}, req,
			func(ctx context.Context, q *pb.CreateTaskApprovalRequest) (*pb.CreateTaskApprovalResponse, error) {
				localCalls++
				sawMarker = len(metadata.ValueFromIncomingContext(ctx, "task-approval-forwarded")) > 0
				return localReply(ctx, q)
			},
			func(pb.TaskApprovalServiceClient, context.Context, *pb.CreateTaskApprovalRequest, ...grpc.CallOption) (*pb.CreateTaskApprovalResponse, error) {
				remoteCalls++
				return nil, remoteErr
			})
		if err != nil {
			t.Fatalf("leader path: unexpected error: %v", err)
		}
		if localCalls != 1 || remoteCalls != 0 {
			t.Errorf("local calls = %d, remote calls = %d; want 1 and 0", localCalls, remoteCalls)
		}
		if sawMarker {
			t.Error("local path must not see the forwarded marker")
		}
		if id := got.GetRecord().GetId(); id != "local-id" {
			t.Errorf("got record id %q, want %q", id, "local-id")
		}
	})

	t.Run("leader serves an already forwarded request locally", func(t *testing.T) {
		t.Parallel()
		md := metadata.MD{"task-approval-forwarded": []string{"1"}}
		ctx := metadata.NewIncomingContext(t.Context(), md)
		var localCalls, remoteCalls int
		got, err := forwardTaskApproval(ctx, func(context.Context) (pb.TaskApprovalServiceClient, func(), error) {
			return nil, func() {}, nil
		}, req,
			func(ctx context.Context, q *pb.CreateTaskApprovalRequest) (*pb.CreateTaskApprovalResponse, error) {
				localCalls++
				return localReply(ctx, q)
			},
			func(pb.TaskApprovalServiceClient, context.Context, *pb.CreateTaskApprovalRequest, ...grpc.CallOption) (*pb.CreateTaskApprovalResponse, error) {
				remoteCalls++
				return nil, remoteErr
			})
		if err != nil {
			t.Fatalf("leader with forwarded marker: unexpected error: %v", err)
		}
		if id := got.GetRecord().GetId(); id != "local-id" {
			t.Errorf("leader served locally with id %q, want %q", id, "local-id")
		}
		if localCalls != 1 || remoteCalls != 0 {
			t.Errorf("local calls = %d, remote calls = %d; want 1 and 0", localCalls, remoteCalls)
		}
	})

	t.Run("forwarded marker is refused instead of forwarded again", func(t *testing.T) {
		t.Parallel()
		md := metadata.MD{"task-approval-forwarded": []string{"1"}}
		ctx := metadata.NewIncomingContext(t.Context(), md)
		var localCalls, remoteCalls int
		got, err := forwardTaskApproval(ctx, func(context.Context) (pb.TaskApprovalServiceClient, func(), error) {
			return &fakeTaskApprovalClient{}, func() {}, nil
		}, req,
			func(ctx context.Context, q *pb.CreateTaskApprovalRequest) (*pb.CreateTaskApprovalResponse, error) {
				localCalls++
				return localReply(ctx, q)
			},
			func(pb.TaskApprovalServiceClient, context.Context, *pb.CreateTaskApprovalRequest, ...grpc.CallOption) (*pb.CreateTaskApprovalResponse, error) {
				remoteCalls++
				return nil, remoteErr
			})
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("got error %v, want Unavailable", err)
		}
		if !strings.Contains(err.Error(), "refresh") {
			t.Errorf("got error %q, want it to ask for a refresh", err)
		}
		if localCalls != 0 || remoteCalls != 0 {
			t.Errorf("local calls = %d, remote calls = %d; want 0 and 0", localCalls, remoteCalls)
		}
		if got != nil {
			t.Errorf("got response %v, want nil", got)
		}
	})

	t.Run("follower path forwards with the marker", func(t *testing.T) {
		t.Parallel()
		fake := &fakeTaskApprovalClient{}
		var closed bool
		var localCalls int
		var gotClient pb.TaskApprovalServiceClient
		var sawMarker bool
		var gotOpts []grpc.CallOption
		got, err := forwardTaskApproval(t.Context(), func(context.Context) (pb.TaskApprovalServiceClient, func(), error) {
			return fake, func() { closed = true }, nil
		}, req,
			func(ctx context.Context, q *pb.CreateTaskApprovalRequest) (*pb.CreateTaskApprovalResponse, error) {
				localCalls++
				return localReply(ctx, q)
			},
			func(client pb.TaskApprovalServiceClient, ctx context.Context, q *pb.CreateTaskApprovalRequest, opts ...grpc.CallOption) (*pb.CreateTaskApprovalResponse, error) {
				gotClient = client
				gotOpts = opts
				md, _ := metadata.FromOutgoingContext(ctx)
				sawMarker = len(md["task-approval-forwarded"]) > 0
				return nil, remoteErr
			})
		if err != remoteErr {
			t.Errorf("got error %v, want the remote error unchanged", err)
		}
		if got != nil {
			t.Errorf("got response %v, want nil", got)
		}
		if localCalls != 0 {
			t.Errorf("local calls = %d on follower path, want 0", localCalls)
		}
		if gotClient != fake {
			t.Errorf("remote got client %T, want the fake backend client", gotClient)
		}
		if !sawMarker {
			t.Error("remote did not receive the forwarded marker on the outgoing context")
		}
		if len(gotOpts) != 1 {
			t.Fatalf("remote got %d call options, want exactly the response-size limit", len(gotOpts))
		}
		size, ok := gotOpts[0].(grpc.MaxRecvMsgSizeCallOption)
		if !ok {
			t.Fatalf("remote got call option of type %T, want grpc.MaxRecvMsgSizeCallOption", gotOpts[0])
		}
		if size.MaxRecvMsgSize != types.MaxTaskApprovalResponseBytes {
			t.Errorf("response size limit = %d, want %d", size.MaxRecvMsgSize, types.MaxTaskApprovalResponseBytes)
		}
		if !closed {
			t.Error("backend connection was not closed")
		}
	})

	t.Run("backend failure propagates without calling local or remote", func(t *testing.T) {
		t.Parallel()
		wantErr := status.Error(codes.Unavailable, "no reachable task approval leader")
		var closeCalled bool
		var localCalls, remoteCalls int
		got, err := forwardTaskApproval(t.Context(), func(context.Context) (pb.TaskApprovalServiceClient, func(), error) {
			return nil, func() { closeCalled = true }, wantErr
		}, req,
			func(context.Context, *pb.CreateTaskApprovalRequest) (*pb.CreateTaskApprovalResponse, error) {
				localCalls++
				return nil, nil
			},
			func(pb.TaskApprovalServiceClient, context.Context, *pb.CreateTaskApprovalRequest, ...grpc.CallOption) (*pb.CreateTaskApprovalResponse, error) {
				remoteCalls++
				return nil, nil
			})
		if err != wantErr {
			t.Errorf("got error %v, want %v", err, wantErr)
		}
		if got != nil {
			t.Errorf("got response %v, want nil", got)
		}
		if localCalls != 0 || remoteCalls != 0 {
			t.Errorf("local calls = %d, remote calls = %d; want 0 and 0", localCalls, remoteCalls)
		}
		if closeCalled {
			t.Error("close ran even though backend failed to produce a connection")
		}
	})
}
