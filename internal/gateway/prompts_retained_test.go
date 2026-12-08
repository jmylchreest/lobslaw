package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/identity"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestPromptOwnershipWithRetainedRecords(t *testing.T) {
	eachPromptImpl(t, func(t *testing.T, registry Prompts) {
		for _, mode := range []string{"optional", "required", "peer"} {
			for _, owner := range []string{"", "anon", "alice", types.AnonymousPromptOwner} {
				for _, caller := range []string{"anon", "alice", types.AnonymousPromptOwner} {
					t.Run(mode+"/"+owner+"/"+caller, func(t *testing.T) {
						var p *Prompt
						var err error
						prompts := registry
						if r, ok := registry.(*RaftPrompts); ok {
							if owner == types.AnonymousPromptOwner {
								p, err = r.Create(NewPrompt{RaisedFor: promptOwner(anonClaims("public")), TTL: time.Hour})
							} else {
								// Retain old ownership without passing through new creation code.
								var rec *pb.PromptRecord
								rec, err = r.store.Create(&pb.PromptRecord{RaisedFor: owner, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))})
								if err == nil {
									p, err = r.Get(rec.Id)
								}
							}
							// A fresh gateway must read the owner from the retained Raft record.
							prompts = NewRaftPrompts(r.store, "restarted", r.caps)
						} else {
							p, err = registry.Create(NewPrompt{RaisedFor: owner, TTL: time.Hour})
						}
						if err != nil {
							t.Fatal(err)
						}
						srv := NewServer(RESTConfig{Prompts: prompts, RequireAuth: mode == "required"}, nil)
						authn := requestAuth{Claims: &types.Claims{UserID: caller}, FromPeer: mode == "peer"}
						want := http.StatusNotFound
						if owner == "alice" && caller == "alice" || owner == types.AnonymousPromptOwner && caller == "anon" {
							want = http.StatusOK
						}
						for _, method := range []string{http.MethodGet, http.MethodPost} {
							req := httptest.NewRequest(method, "/v1/prompts/"+p.ID, strings.NewReader(`{"approve":true}`))
							w := httptest.NewRecorder()
							if method == http.MethodGet {
								srv.handlePromptGet(w, req, p.ID, authn)
							} else {
								srv.handlePromptResolve(w, req, p.ID, authn)
							}
							if w.Code != want {
								t.Errorf("%s: status %d, want %d: %s", method, w.Code, want, w.Body.String())
							}
						}
						snap, err := prompts.Get(p.ID)
						if err != nil {
							t.Fatal(err)
						}
						if (snap.Decision == PromptApproved) != (want == http.StatusOK) {
							t.Fatalf("unexpected retained decision: %s", snap.Decision)
						}
					})
				}
			}
		}
	})
}

func TestTypedAnonymousChatRecordsExplicitOwner(t *testing.T) {
	for _, bot := range []string{"", "worker"} {
		t.Run(bot, func(t *testing.T) {
			backend := NewServer(RESTConfig{Prompts: NewPromptRegistry(), Bots: &memBots{recs: map[string]*pb.BotRecord{"worker": {Id: "worker", Owner: "user:anon"}}}}, &approvalConsoleRunner{})
			client := testConsoleClient(t, backend)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			stream, err := client.ChatConsole(ctx, &pb.ChatConsoleRequest{Identity: consoleIdentity(anonClaims("public")), Bot: bot, Message: "write"})
			if err != nil {
				t.Fatal(err)
			}
			for {
				event, err := stream.Recv()
				if err != nil {
					t.Fatal(err)
				}
				id := event.GetNeedsConfirmation().GetPromptId()
				if id == "" {
					continue
				}
				p, err := backend.cfg.Prompts.Get(id)
				if err != nil || p.RaisedFor != types.AnonymousPromptOwner {
					t.Fatalf("anonymous prompt = %+v, err=%v", p, err)
				}
				query := &pb.QueryConsoleRequest{Identity: consoleTestIdentity(), Query: &pb.QueryConsoleRequest_Prompt{Prompt: &pb.ConsoleTarget{Id: id}}}
				if _, err := client.QueryConsole(ctx, query); status.Code(err) != codes.NotFound {
					t.Fatalf("authenticated caller read anonymous prompt: %v", err)
				}
				query.Identity = consoleIdentity(anonClaims("public"))
				if _, err := client.QueryConsole(ctx, query); err != nil {
					t.Fatal(err)
				}
				_, err = client.MutateConsole(ctx, &pb.MutateConsoleRequest{Identity: query.Identity, Operation: &pb.MutateConsoleRequest_ResolvePrompt{ResolvePrompt: &pb.ConsolePromptDecision{Id: id}}})
				if err != nil {
					t.Fatal(err)
				}
				return
			}
		})
	}
}

func TestChannelPromptsRejectReservedOwners(t *testing.T) {
	ctx := context.Background()
	for _, owner := range []string{"", "anon", types.AnonymousPromptOwner, "alice"} {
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
	for _, prompts := range []*fakePrompts{{}, {err: errors.New("unavailable")}, {prompt: &Prompt{RaisedFor: "tg-1"}}} {
		telegram := &TelegramHandler{cfg: TelegramConfig{Prompts: prompts}}
		want := prompts.prompt != nil
		if got := telegram.mayResolve(t.Context(), "p", &tgCallbackQuery{From: &tgUser{ID: 1}}); got != want {
			t.Errorf("Telegram lookup err=%v: allowed=%v, want %v", prompts.err, got, want)
		}
		if want {
			prompts.prompt.RaisedFor = "slack-T0-U1"
		}
		slack := &SlackHandler{cfg: SlackConfig{Prompts: prompts}}
		if got := slack.mayResolve(t.Context(), "p", "T0", "U1", "", ""); got != want {
			t.Errorf("Slack lookup err=%v: allowed=%v, want %v", prompts.err, got, want)
		}
	}
}
