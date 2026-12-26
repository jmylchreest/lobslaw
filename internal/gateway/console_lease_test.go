package gateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type leaseConsoleStream struct {
	grpc.ServerStreamingServer[pb.ChatConsoleResponse]
	ctx    context.Context
	events []*pb.ChatConsoleResponse
}

func (s *leaseConsoleStream) Context() context.Context { return s.ctx }
func (s *leaseConsoleStream) Send(event *pb.ChatConsoleResponse) error {
	s.events = append(s.events, event)
	return nil
}

func TestConsoleApprovalLeaseLossInterruptsStreams(t *testing.T) {
	for _, caller := range []string{"grpc", "retained"} {
		t.Run(caller, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				leaser := &fakeLeaser{beatErr: errors.New("ownership CAS failed"), beatErrAt: 1}
				runner := &approvalConsoleRunner{resumed: make(chan turn.Request, 1)}
				s := NewServer(RESTConfig{Prompts: NewPromptRegistry(), Logger: discardLogger()}, runner)
				s.gate.WithLeaser(leaser, time.Second)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				stream := &leaseConsoleStream{ctx: peer.NewContext(ctx, &peer.Peer{AuthInfo: credentials.TLSInfo{State: tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{}}}}}})}
				request := chatTurnRequest{ID: "turn", Message: "write", SessionID: "session"}
				if caller == "retained" {
					if _, _, err := s.chatTurns.create("alice", request, cancel); err != nil {
						t.Fatal(err)
					}
				}
				var streamErr error
				done := make(chan struct{})
				go func() {
					defer close(done)
					if caller == "grpc" {
						streamErr = s.ChatConsole(&pb.ChatConsoleRequest{Identity: consoleTestIdentity(), Message: request.Message, SessionId: request.SessionID, TurnId: request.ID}, stream)
					} else {
						s.executeChatTurn(ctx, &types.Claims{UserID: "alice"}, request, "", botChatJob{}, nil, func() {}, cancel, nil)
					}
				}()
				synctest.Wait()
				if caller == "grpc" {
					waiting := false
					for _, event := range stream.events {
						waiting = waiting || event.GetNeedsConfirmation() != nil
					}
					if !waiting {
						t.Fatalf("not waiting for approval: %v", stream.events)
					}
				} else if got := s.chatTurns.get("alice", request.ID); got.State != "waiting" {
					t.Fatalf("not waiting for approval: %+v", got)
				}
				synctest.Sleep(time.Second)
				<-done
				if caller == "grpc" {
					if status.Code(streamErr) != codes.Aborted || !strings.Contains(streamErr.Error(), ErrLeaseLost.Error()) {
						t.Errorf("stream interruption = %v", streamErr)
					}
					for _, event := range stream.events {
						if event.GetFinal() != nil {
							t.Errorf("stale final result: %v", event)
						}
					}
				} else {
					got := s.chatTurns.get("alice", request.ID)
					if got.State != "failed" {
						t.Fatalf("retained turn state = %s: %+v", got.State, got)
					}
					if got.Event != "error" || !strings.Contains(string(got.Data), ErrLeaseLost.Error()) {
						t.Errorf("retained interruption = %+v", got)
					}
				}
				if len(runner.resumed) != 0 {
					t.Error("lost turn resumed")
				}
			})
		})
	}
}
