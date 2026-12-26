package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestPromptOwnershipWithRetainedRecords(t *testing.T) {
	for _, impl := range []string{"in-memory", "raft"} {
		t.Run(impl, func(t *testing.T) {
			t.Parallel()
			var registry Prompts = NewPromptRegistry()
			var reload func() *RaftPrompts
			if impl == "raft" {
				registry, reload = newReloadableRaftPrompts(t)
			}
			type testCase struct {
				mode, owner, caller, id string
			}
			var cases []testCase
			for _, mode := range []string{"optional", "required", "peer", "console"} {
				for _, owner := range []string{"", "anon", "alice", "anonymous:\x00"} {
					for _, caller := range []string{"", "anon", "alice", "anonymous:\x00"} {
						var id string
						if r, ok := registry.(*RaftPrompts); ok {
							// Write retained owners directly, without the gateway creation path.
							rec, err := r.store.Create(&pb.PromptRecord{RaisedFor: owner, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))})
							if err != nil {
								t.Fatal(err)
							}
							id = rec.Id
						} else {
							p, err := registry.Create(NewPrompt{RaisedFor: owner, TTL: time.Hour})
							if err != nil {
								t.Fatal(err)
							}
							id = p.ID
						}
						cases = append(cases, testCase{mode, owner, caller, id})
					}
				}
			}
			if reload != nil {
				registry = reload()
			}
			client := testConsoleClient(t, NewServer(RESTConfig{Prompts: registry}, nil))
			for _, tc := range cases {
				t.Run(tc.mode+"/"+tc.owner+"/"+tc.caller, func(t *testing.T) {
					allowed := tc.owner != "" && tc.owner != types.AnonymousUserID && tc.owner == tc.caller
					authn := requestAuth{Claims: &types.Claims{UserID: tc.caller}, FromPeer: tc.mode == "peer"}
					if tc.mode == "console" {
						// Empty identities are rejected before the console operation is dispatched.
						want := codes.NotFound
						if tc.caller == "" {
							want = codes.InvalidArgument
						} else if allowed {
							want = codes.OK
						}
						identity := consoleIdentity(authn.Claims)
						_, readErr := client.QueryConsole(t.Context(), &pb.QueryConsoleRequest{Identity: identity, Query: &pb.QueryConsoleRequest_Prompt{Prompt: &pb.ConsoleTarget{Id: tc.id}}})
						_, resolveErr := client.MutateConsole(t.Context(), &pb.MutateConsoleRequest{Identity: identity, Operation: &pb.MutateConsoleRequest_ResolvePrompt{ResolvePrompt: &pb.ConsolePromptDecision{Id: tc.id, Approve: true}}})
						if status.Code(readErr) != want || status.Code(resolveErr) != want {
							t.Fatalf("read=%v resolve=%v, want %v", readErr, resolveErr, want)
						}
					} else {
						srv := NewServer(RESTConfig{Prompts: registry, RequireAuth: tc.mode == "required"}, nil)
						want := http.StatusNotFound
						if allowed {
							want = http.StatusOK
						}
						for _, method := range []string{http.MethodGet, http.MethodPost} {
							req := httptest.NewRequest(method, "/v1/prompts/"+tc.id, strings.NewReader(`{"approve":true}`))
							w := httptest.NewRecorder()
							if method == http.MethodGet {
								srv.handlePromptGet(w, req, tc.id, authn)
							} else {
								srv.handlePromptResolve(w, req, tc.id, authn)
							}
							if w.Code != want {
								t.Errorf("%s: status %d, want %d: %s", method, w.Code, want, w.Body.String())
							}
						}
					}
					snap, err := registry.Get(tc.id)
					if err != nil || (snap.Decision == PromptApproved) != allowed {
						t.Fatalf("unexpected retained decision: %+v, err=%v", snap, err)
					}
				})
			}
		})
	}
}

func TestTypedAnonymousChatRequiresAuthentication(t *testing.T) {
	for _, bot := range []string{"", "worker"} {
		t.Run(bot, func(t *testing.T) {
			registry := NewPromptRegistry()
			runner := &approvalConsoleRunner{resumed: make(chan turn.Request, 1)}
			backend := NewServer(RESTConfig{ConfirmationTTL: time.Minute, Prompts: registry, Bots: &memBots{recs: map[string]*pb.BotRecord{"worker": {Id: "worker", Owner: "user:anon"}}}}, runner)
			client := testConsoleClient(t, backend)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			stream, err := client.ChatConsole(ctx, &pb.ChatConsoleRequest{Identity: consoleIdentity(anonClaims("public")), Bot: bot, Message: "write"})
			if err != nil {
				t.Fatal(err)
			}
			var guidance string
			for {
				event, err := stream.Recv()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if event.GetNeedsConfirmation() != nil {
					t.Fatal("anonymous turn registered an unanswerable prompt")
				}
				if bot == "" && event.GetFinal() != nil {
					final := event.GetFinal()
					if !final.GetNeedsConfirmation() || final.GetPromptId() != "" {
						t.Fatalf("unexpected confirmation shape: %v", final)
					}
					guidance = final.GetConfirmationReason()
				} else if bot != "" {
					guidance = event.GetError().GetMessage()
				}
			}
			want := "write needs approval; approval requires an authenticated caller; retry with a bearer token and Accept: text/event-stream"
			if guidance != want {
				t.Fatalf("missing authentication guidance: %q", guidance)
			}
			if len(registry.prompts) != 0 || len(runner.resumed) != 0 {
				t.Fatal("anonymous confirmation registered a prompt or resumed the action")
			}
		})
	}
}

func TestRetainedAnonymousChatRequiresAuthentication(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		registry := NewPromptRegistry()
		runner := &approvalConsoleRunner{resumed: make(chan turn.Request, 1)}
		s := NewServer(RESTConfig{Prompts: registry, TypingInterval: -1, InterimTimeout: -1, HardTimeout: time.Minute}, runner)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		request := chatTurnRequest{ID: "turn", Message: "write", SessionID: "session"}
		if _, _, err := s.chatTurns.create(types.AnonymousUserID, request, cancel); err != nil {
			t.Fatal(err)
		}
		started := time.Now()
		s.executeChatTurn(ctx, anonClaims("public"), request, "", botChatJob{}, nil, func() {}, cancel, nil)
		if elapsed := time.Since(started); elapsed != 0 {
			t.Errorf("confirmation advanced the clock by %v", elapsed)
		}
		got := s.chatTurns.get(types.AnonymousUserID, request.ID)
		var result pb.ConsoleReply
		if err := protojson.Unmarshal(got.Data, &result); err != nil {
			t.Fatal(err)
		}
		want := "write needs approval; approval requires an authenticated caller; retry with a bearer token and Accept: text/event-stream"
		if got.State != "completed" || got.Event != "final" || !result.NeedsConfirmation || result.ConfirmationReason != want || result.PromptId != "" {
			t.Errorf("missing final authentication guidance: %+v", got)
		}
		if len(registry.prompts) != 0 || len(runner.resumed) != 0 {
			t.Fatal("anonymous confirmation registered a prompt or resumed the action")
		}
	})
}

func TestChannelPromptsRejectReservedOwners(t *testing.T) {
	ctx := context.Background()
	for _, owner := range []string{"", "anon", "alice"} {
		t.Run(owner, func(t *testing.T) {
			resolver := identity.NewResolver(map[string]string{"tg-1": owner, "slack-T0-U1": owner})
			registry := NewPromptRegistry()
			h := &TelegramHandler{cfg: TelegramConfig{Identity: resolver, Prompts: registry}, log: discardLogger(), base: "https://telegram.invalid", client: &http.Client{Transport: pendingScopeTransport{}}}
			p, err := registry.Create(NewPrompt{RaisedFor: owner, Channel: "telegram", ChannelID: "1", TTL: time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			q := &tgCallbackQuery{From: &tgUser{ID: 1}}
			want := owner == "alice"
			if !want && h.principalFor(ctx, q.From) != "tg-1" {
				t.Fatal("reserved Telegram principal did not fall back to the channel id")
			}
			if got := h.mayResolve(ctx, p.ID, q); got != want {
				t.Errorf("Telegram mayResolve=%v, want %v", got, want)
			}
			if got := h.isAudience(ctx, q.From, owner); got != want {
				t.Errorf("Telegram audience=%v, want %v", got, want)
			}
			if _, err := h.pendingReview(p.ID, 1, owner); (err == nil) != want {
				t.Errorf("Telegram review err=%v, want allowed=%v", err, want)
			}
			slack := &SlackHandler{cfg: SlackConfig{Identity: resolver, Prompts: &fakePrompts{prompt: p}}, log: discardLogger(), api: newSlackAPI("test", "", &http.Client{Transport: pendingScopeTransport{}})}
			if !want && slack.principalFor(ctx, "T0", "U1") != "slack-T0-U1" {
				t.Fatal("reserved Slack principal did not fall back to the channel id")
			}
			if got := slack.mayResolve(ctx, p.ID, "T0", "U1", "", ""); got != want {
				t.Errorf("Slack mayResolve=%v, want %v", got, want)
			}
			if got := slack.isAudience(ctx, "T0", "U1", owner); got != want {
				t.Errorf("Slack audience=%v, want %v", got, want)
			}
			h.cfg.UnknownUserScope = "public"
			h.cfg.CommandAuthorizer = fakeAuthz{allow: true}
			calls := 0
			h.cfg.Calendar = func(context.Context, *types.Claims, CalendarRequest) (any, error) {
				calls++
				return nil, nil
			}
			p, err = registry.Create(NewPrompt{RaisedFor: owner, Channel: "telegram", ChannelID: "1", Action: "calendar:ui", Resource: `{"action":"apply"}`, TTL: time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			q.Data = "cal:do:" + p.ID
			q.Message = &tgMessage{Chat: tgChat{ID: 1, Type: "private"}}
			h.handleCalendarCallback(ctx, q)
			if (calls == 1) != want {
				t.Errorf("calendar calls=%d, want allowed=%v", calls, want)
			}
		})
	}
}

func TestChannelPromptLookupMustSucceed(t *testing.T) {
	for _, prompts := range []*fakePrompts{{}, {err: ErrPromptNotFound}, {err: errors.New("unavailable")}, {prompt: &Prompt{RaisedFor: "tg-1"}}} {
		telegram := &TelegramHandler{cfg: TelegramConfig{Prompts: prompts}}
		want := prompts.prompt != nil || errors.Is(prompts.err, ErrPromptNotFound)
		if got := telegram.mayResolve(t.Context(), "p", &tgCallbackQuery{From: &tgUser{ID: 1}}); got != want {
			t.Errorf("Telegram lookup err=%v: allowed=%v, want %v", prompts.err, got, want)
		}
		if prompts.prompt != nil {
			prompts.prompt.RaisedFor = "slack-T0-U1"
		}
		slack := &SlackHandler{cfg: SlackConfig{Prompts: prompts}}
		if got := slack.mayResolve(t.Context(), "p", "T0", "U1", "", ""); got != want {
			t.Errorf("Slack lookup err=%v: allowed=%v, want %v", prompts.err, got, want)
		}
	}
}
