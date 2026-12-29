package compute

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type recordingRunner struct {
	last     turn.Request
	approved bool
}

func (r *recordingRunner) Run(_ context.Context, req turn.Request) (*turn.Response, error) {
	r.last = req
	return &turn.Response{Reply: "hello " + req.Claims.UserID}, nil
}

func (r *recordingRunner) Resume(ctx context.Context, req turn.Request, _ []turn.Message) (*turn.Response, error) {
	r.last = req
	r.approved = turn.Approved(ctx, "tool:exec", "read_file") && !turn.Approved(ctx, "tool:exec", "read_file")
	return &turn.Response{Reply: "resumed " + req.Claims.UserID}, nil
}

func TestRemoteResumeTransfersApprovalOnce(t *testing.T) {
	t.Parallel()
	rec := &recordingRunner{}
	remote := &RemoteRunner{client: startTurnRPC(t, rec)}
	ctx := turn.WithTurnApproval(context.Background(), "tool:exec", "read_file")
	req := turn.Request{Claims: &types.Claims{UserID: "alice"}}
	if _, err := remote.Resume(ctx, req, nil); err != nil {
		t.Fatal(err)
	}
	if !rec.approved || turn.ApprovalPending(ctx) {
		t.Fatal("approval was not transferred exactly once")
	}
	if _, err := remote.Resume(ctx, req, nil); err != nil {
		t.Fatal(err)
	}
	if rec.approved {
		t.Fatal("approval replayed across RPCs")
	}
}

func startTurnRPC(t *testing.T, runner turn.Runner) lobslawv1.AgentServiceClient {
	t.Helper()
	return startTurnServiceRPC(t, NewTurnServer(runner))
}

func startTurnServiceRPC(t *testing.T, server lobslawv1.AgentServiceServer) lobslawv1.AgentServiceClient {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	lobslawv1.RegisterAgentServiceServer(srv, server)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("passthrough:///turn-rpc",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return lobslawv1.NewAgentServiceClient(conn)
}

func TestRemoteTurnPreservesAuthenticatedUser(t *testing.T) {
	t.Parallel()
	rec := &recordingRunner{}
	client := startTurnRPC(t, rec)
	remote := &RemoteRunner{client: client}

	resp, err := remote.Run(context.Background(), turn.Request{
		Message:   "hi",
		Claims:    &types.Claims{UserID: "alice", Scope: "household", Roles: []string{"member"}},
		Principal: identity.User("alice"),
		TurnID:    "t1",
		Channel:   "rest",
		ChannelID: "alice:default",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp == nil || resp.Reply != "hello alice" {
		t.Fatalf("reply = %+v", resp)
	}
	if rec.last.Claims == nil || rec.last.Claims.UserID != "alice" {
		t.Fatalf("server saw claims %+v, want alice — the peer node must not become the user", rec.last.Claims)
	}
	if rec.last.Principal != identity.User("alice") {
		t.Errorf("principal = %q, want user:alice", rec.last.Principal)
	}
	if rec.last.Claims.UserID == "passthrough:///turn-rpc" {
		t.Fatal("peer address was substituted for the user")
	}
}

func TestRemoteTurnRefusesEmptyClaims(t *testing.T) {
	t.Parallel()
	client := startTurnRPC(t, &recordingRunner{})
	_, err := client.RunTurn(context.Background(), &lobslawv1.RunTurnRequest{Message: "hi"})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty claims: %v, want InvalidArgument", err)
	}
}

func TestRemoteTurnRefusesBlankUserID(t *testing.T) {
	t.Parallel()
	client := startTurnRPC(t, &recordingRunner{})
	_, err := client.RunTurn(context.Background(), &lobslawv1.RunTurnRequest{
		Message: "hi",
		Claims:  &lobslawv1.Claims{UserId: ""},
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("blank user_id: %v, want InvalidArgument", err)
	}
}

func TestRemoteResumePreservesUser(t *testing.T) {
	t.Parallel()
	rec := &recordingRunner{}
	remote := &RemoteRunner{client: startTurnRPC(t, rec)}
	resp, err := remote.Resume(context.Background(), turn.Request{
		Message: "again",
		Claims:  &types.Claims{UserID: "bob"},
	}, []turn.Message{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Reply != "resumed bob" {
		t.Errorf("reply = %q", resp.Reply)
	}
	if rec.last.Claims.UserID != "bob" {
		t.Errorf("server user = %q, want bob", rec.last.Claims.UserID)
	}
}

func TestRemoteAvailableWhenPingSucceeds(t *testing.T) {
	t.Parallel()
	remote := &RemoteRunner{client: startTurnRPC(t, &recordingRunner{})}
	if !remote.Available(context.Background()) {
		t.Fatal("reachable backend must report available")
	}
}

func TestRemoteUnavailableWhenBackendMissing(t *testing.T) {
	t.Parallel()
	if (&RemoteRunner{}).Available(context.Background()) {
		t.Fatal("nil client must not report available")
	}
}

func TestTurnIdentityPrefersRequestPrincipal(t *testing.T) {
	t.Parallel()
	agent, err := NewAgent(AgentConfig{
		Provider: NewMockProvider(MockResponse{Content: "ok"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	got := agent.TurnIdentityFor(ProcessMessageRequest{
		Claims:    &types.Claims{UserID: "alice"},
		Principal: identity.User("alice"),
	})
	if got.Principal != identity.User("alice") {
		t.Errorf("principal = %q, want user:alice", got.Principal)
	}
	if got.UserID != "alice" {
		t.Errorf("user = %q", got.UserID)
	}
}

func TestPingFailsWithoutLocalCompute(t *testing.T) {
	t.Parallel()
	client := startTurnRPC(t, nil)
	_, err := client.Ping(context.Background(), &lobslawv1.PingRequest{})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("ping with no runner: %v, want FailedPrecondition", err)
	}
}

type completedTurn struct {
	resp *turn.Response
	err  error
}

type observingTurnRunner struct {
	turn.Runner
	done chan completedTurn
}

func (r observingTurnRunner) Run(ctx context.Context, req turn.Request) (*turn.Response, error) {
	resp, err := r.Runner.Run(ctx, req)
	r.done <- completedTurn{resp, err}
	return resp, err
}

func (r observingTurnRunner) Resume(ctx context.Context, req turn.Request, prior []turn.Message) (*turn.Response, error) {
	resp, err := r.Runner.Resume(ctx, req, prior)
	r.done <- completedTurn{resp, err}
	return resp, err
}

func TestRemoteTurnEndsWithItsRPC(t *testing.T) {
	for _, resume := range []bool{false, true} {
		for _, deadline := range []bool{false, true} {
			t.Run(fmt.Sprintf("resume=%v/deadline=%v", resume, deadline), func(t *testing.T) {
				started := make(chan struct{})
				calls := 0
				provider := deadlineProvider(func(ctx context.Context, _ ChatRequest) (*ChatResponse, error) {
					calls++
					if calls == 1 {
						close(started)
						<-ctx.Done()
						return nil, ctx.Err()
					}
					return &ChatResponse{Content: "timeout summary"}, nil
				})
				env := newTestEnv(t)
				a, err := NewAgent(AgentConfig{Provider: provider, Executor: env.executor})
				if err != nil {
					t.Fatal(err)
				}
				done := make(chan completedTurn, 1)
				remote := &RemoteRunner{client: startTurnRPC(t, observingTurnRunner{Runner: a, done: done})}
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				timeout := 10 * time.Second
				if deadline {
					timeout = time.Second
				}
				ctx, stop := context.WithTimeout(ctx, timeout)
				defer stop()
				rpcDone := make(chan error, 1)
				go func() {
					req := turn.Request{Message: "hi", Claims: &types.Claims{UserID: "alice"}}
					var err error
					if resume {
						_, err = remote.Resume(ctx, req, []turn.Message{{Role: "user", Content: "hi"}})
					} else {
						_, err = remote.Run(ctx, req)
					}
					rpcDone <- err
				}()
				select {
				case <-started:
				case <-time.After(5 * time.Second):
					t.Fatal("provider did not start")
				}
				if !deadline {
					cancel(turn.ErrLeaseLost)
				}
				if err := <-rpcDone; status.Code(err) != map[bool]codes.Code{false: codes.Canceled, true: codes.DeadlineExceeded}[deadline] {
					t.Fatalf("client error=%v", err)
				}
				select {
				case result := <-done:
					// A deadline can reach compute as the client's cancellation before its own timer fires.
					ended := errors.Is(result.err, context.Canceled) || (deadline && errors.Is(result.err, context.DeadlineExceeded))
					if calls != 1 || !ended {
						t.Fatalf("calls=%d err=%v, want one provider call and the RPC's end", calls, result.err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("compute did not stop")
				}
			})
		}
	}
}

// failingTurnRunner fails every turn with err, or with its context's error when err is nil.
type failingTurnRunner struct{ err error }

func (r failingTurnRunner) fail(ctx context.Context) error {
	if r.err != nil {
		return fmt.Errorf("provider: %w", r.err)
	}
	return fmt.Errorf("provider: %w", ctx.Err())
}

func (r failingTurnRunner) Run(ctx context.Context, _ turn.Request) (*turn.Response, error) {
	return nil, r.fail(ctx)
}

func (r failingTurnRunner) Resume(ctx context.Context, _ turn.Request, _ []turn.Message) (*turn.Response, error) {
	return nil, r.fail(ctx)
}

// The server can see the RPC's deadline before the client does; the code it sends must still say so.
// A runner's own timeout, or any other failure, is still the server's.
func TestATurnEndedByItsRPCKeepsTheRPCsCode(t *testing.T) {
	t.Parallel()
	req := &lobslawv1.RunTurnRequest{Claims: &lobslawv1.Claims{UserId: "alice"}}
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want codes.Code
	}{
		{"rpc deadline", expired, nil, codes.DeadlineExceeded},
		{"rpc cancelled", cancelled, nil, codes.Canceled},
		{"runner deadline, live rpc", t.Context(), context.DeadlineExceeded, codes.Internal},
		{"runner cancelled, live rpc", t.Context(), context.Canceled, codes.Internal},
		{"runner failure, ended rpc", expired, errors.New("provider refused"), codes.Internal},
	} {
		s := NewTurnServer(failingTurnRunner{err: tc.err})
		if _, err := s.RunTurn(tc.ctx, req); status.Code(err) != tc.want {
			t.Errorf("%s: RunTurn = %v, want %v", tc.name, err, tc.want)
		}
		if _, err := s.ResumeTurn(tc.ctx, &lobslawv1.ResumeTurnRequest{Request: req}); status.Code(err) != tc.want {
			t.Errorf("%s: ResumeTurn = %v, want %v", tc.name, err, tc.want)
		}
	}
}
