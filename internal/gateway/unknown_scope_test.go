package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

type scopeTransport struct{ calls atomic.Int64 }

func (s *scopeTransport) RoundTrip(*http.Request) (*http.Response, error) {
	s.calls.Add(1)
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"ok":true,"ts":"1.1"}`)),
		Header:     make(http.Header),
	}, nil
}

func TestChannelUserScope(t *testing.T) {
	t.Parallel()
	for _, scope := range []string{"", " \t\n"} {
		t.Run(scope, func(t *testing.T) {
			for _, fallback := range []string{"public", "reject", ""} {
				slack := &SlackHandler{cfg: SlackConfig{
					UserScopes: map[string]string{"alice": scope}, UnknownUserScope: fallback,
				}}
				telegram := &TelegramHandler{cfg: TelegramConfig{
					UserIDScopes: map[int64]string{1: scope}, UnknownUserScope: fallback,
				}}
				if _, ok := slack.resolveScope("alice"); ok {
					t.Fatal("empty Slack mapping admitted")
				}
				if _, ok := telegram.resolveScope(&tgUser{ID: 1}); ok {
					t.Fatal("empty Telegram mapping admitted")
				}
			}
			if _, ok := channelUserScope("", false, scope); ok {
				t.Fatal("empty fallback admitted")
			}
		})
	}
	for _, scope := range []string{"owner", "denied", "deny", "none", "reject"} {
		if got, ok := channelUserScope(scope, true, "reject"); !ok || got != scope {
			t.Fatalf("explicit mapping = (%q, %v), want (%q, true)", got, ok, scope)
		}
	}
}

func TestSlackUnknownUserRejectionScopes(t *testing.T) {
	t.Parallel()
	scopes := []string{"", " \t\n", "public"}
	for _, word := range []string{"denied", "deny", "none", "reject"} {
		scopes = append(scopes, word, " \t"+strings.ToUpper(word)+"\n")
	}
	for _, scope := range scopes {
		for _, path := range []string{"message", "app_mention", "slash"} {
			for _, mapped := range []bool{false, true} {
				name := scope + "/" + path + "/unmapped"
				if mapped {
					name = scope + "/" + path + "/mapped"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					store := newFakeSessionStore()
					transport := &scopeTransport{}
					runner := &captureRunner{}
					cfg := SlackConfig{
						BotToken: "xoxb-test", AppToken: "xapp-test", Logger: discardLogger(),
						HTTPClient:      &http.Client{Transport: transport},
						AllowedChannels: []string{"*"}, UnknownUserScope: scope, Sessions: store,
						CommandAuthorizer: fakeAuthz{allow: true},
					}
					if mapped {
						cfg.UserScopes = map[string]string{"U0ALICE": "owner"}
					}
					h, err := NewSlackHandler(cfg, runner)
					if err != nil {
						t.Fatal(err)
					}
					ev := dmEvent("hello")
					if path == "app_mention" {
						ev.Event.Type = path
						ev.Event.ChannelType = "channel"
					}
					ref := SessionRef{Channel: ChannelSlack, ChannelID: conversationID(ev.Event),
						UserID: h.principalFor(context.Background(), ev.TeamID, ev.Event.User)}
					prior := []compute.Message{{Role: "user", Content: "earlier message"}}
					if _, err := store.Append(context.Background(), ref, "earlier-turn", prior); err != nil {
						t.Fatal(err)
					}
					var commandScope string
					h.commands.Register(&Command{Name: "scope", Handler: func(_ context.Context, req CommandRequest) (string, error) {
						commandScope = req.Claims.Scope
						return "ok", nil
					}})
					if path == "slash" {
						h.handleSlashCommand(context.Background(), slackSlashCommand{
							UserID: ev.Event.User, ChannelID: ev.Event.Channel, Command: "/scope",
						})
					} else {
						h.handleEvent(context.Background(), ev)
					}
					wantScope := ""
					if mapped {
						wantScope = "owner"
					} else if scope == "public" {
						wantScope = "public"
					}
					req := runner.lastRequest()
					switch {
					case wantScope == "":
						if req.Message != "" || commandScope != "" || transport.calls.Load() != 0 || store.appends != 1 {
							t.Fatal("rejected sender ran a turn, received output or changed the transcript")
						}
					case path == "slash":
						if commandScope != wantScope {
							t.Fatalf("command scope = %q, want %q", commandScope, wantScope)
						}
					case req.Message != "hello" || req.Claims == nil || req.Claims.Scope != wantScope || len(req.ConversationHistory) != 1:
						t.Fatalf("accepted sender request = %+v", req)
					}
				})
			}
		}
	}
}

func TestUnknownUserRejectionScopes(t *testing.T) {
	t.Parallel()
	for _, word := range []string{"denied", "deny", "none", "reject"} {
		for _, scope := range []string{word, " \t" + strings.ToUpper(word) + "\n"} {
			t.Run(scope, func(t *testing.T) {
				t.Parallel()
				runner := &captureRunner{}
				h, err := NewTelegramHandler(TelegramConfig{BotToken: "token", WebhookSecret: tgTestSecret, UnknownUserScope: scope}, runner)
				if err != nil {
					t.Fatal(err)
				}
				for _, from := range []*tgUser{nil, {ID: 999}} {
					if _, ok := h.resolveScope(from); ok {
						t.Fatal("unmapped Telegram user admitted")
					}
				}
				update := `{"update_id":1,"message":{"message_id":1,"from":{"id":999},"chat":{"id":999,"type":"private"},"text":"hello"}}`
				if rec := postUpdate(t, h, tgTestSecret, update); rec.Code != http.StatusOK {
					t.Fatalf("Telegram acknowledgement: %d", rec.Code)
				}
				if runner.lastRequest().Message != "" {
					t.Fatal("unmapped Telegram user started a turn")
				}
				srv := NewServer(RESTConfig{DefaultScope: scope, JWTValidator: webAuthValidator(t)}, runner)
				for _, token := range []string{"", "Bearer invalid"} {
					req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"hello"}`))
					req.Header.Set("Authorization", token)
					w := httptest.NewRecorder()
					srv.handleMessages(w, req)
					if w.Code != http.StatusUnauthorized {
						t.Fatalf("anonymous REST status: %d", w.Code)
					}
				}
				req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"hello"}`))
				req.Header.Set("Authorization", "Bearer "+mintJWTWith(t, "alice", nil))
				if claims, err := srv.authenticate(req, false); err != nil || claims.UserID != "alice" {
					t.Fatalf("authenticated REST claims=%v err=%v", claims, err)
				}
			})
		}
	}
}

func TestRESTScopeDoesNotAdmitMessagingUsers(t *testing.T) {
	t.Parallel()
	loaded, err := config.Load(config.LoadOptions{Path: "../../deploy/docker/config.toml", SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	cfg := loaded.Gateway
	slack := &SlackHandler{cfg: SlackConfig{UnknownUserScope: cfg.UnknownUserScope}}
	telegram := &TelegramHandler{cfg: TelegramConfig{UnknownUserScope: cfg.UnknownUserScope}}
	if _, ok := slack.resolveScope("unmapped"); ok {
		t.Error("unmapped Slack user admitted")
	}
	if _, ok := telegram.resolveScope(&tgUser{ID: 999}); ok {
		t.Error("unmapped Telegram user admitted")
	}
}
