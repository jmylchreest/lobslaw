package gateway

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

// pendingScope remembers what a confirmation is about so an "approve
// for this chat" tap can record a matching grant. Every path that
// resolves a prompt has to consume it: the plain approve and deny
// verbs never needed it, and the grant helpers used to return early
// when no approvals store was wired. Both left the entry behind, and
// an untapped prompt's entry now goes when the prompt expires, so
// nothing leaks on a process designed to run for months.

func TestTelegramTakePendingScopeIsIdempotent(t *testing.T) {
	t.Parallel()

	h := &TelegramHandler{
		pendingScope: map[string]scopedOperation{
			"p1": {action: "tool:exec", resource: "write_file"},
		},
	}

	op, ok := h.takePendingScope("p1")
	if !ok || op.resource != "write_file" {
		t.Fatalf("first take = (%+v,%v), want the recorded operation", op, ok)
	}
	if _, ok := h.takePendingScope("p1"); ok {
		t.Fatal("a second take replayed an operation that was already consumed")
	}
	if len(h.pendingScope) != 0 {
		t.Fatalf("map still holds %d entries", len(h.pendingScope))
	}
}

// The failing case that motivated the fix: no approvals store wired,
// so the grant cannot be recorded — and the entry used to survive.
func TestTelegramGrantWithoutStoreStillConsumesTheScope(t *testing.T) {
	t.Parallel()

	h := &TelegramHandler{
		cfg: TelegramConfig{}, // nil Approvals and ApprovalRules
		log: discardLogger(),
		pendingScope: map[string]scopedOperation{
			"p1": {action: "tool:exec", resource: "write_file", subject: "user:alice"},
			"p2": {action: "tool:exec", resource: "write_file", subject: "user:alice"},
		},
	}
	q := &tgCallbackQuery{Message: &tgMessage{Chat: tgChat{ID: 1, Type: "private"}}}

	if h.grantForSession(t.Context(), "p1", q) != "" {
		t.Error("a session grant was reported with no approvals store")
	}
	if h.grantAlways(t.Context(), "p2", q) != "" {
		t.Error("a permanent grant was reported with no rules store")
	}
	if len(h.pendingScope) != 0 {
		t.Fatalf("failed grants left %d entries behind", len(h.pendingScope))
	}
}

func TestSlackTakePendingScopeIsIdempotent(t *testing.T) {
	t.Parallel()

	h := &SlackHandler{
		pendingScope: map[string]scopedOperation{
			"p1": {action: "tool:exec", resource: "write_file"},
		},
	}
	if _, ok := h.takePendingScope("p1"); !ok {
		t.Fatal("first take found nothing")
	}
	if _, ok := h.takePendingScope("p1"); ok {
		t.Fatal("a second take replayed a consumed operation")
	}
	if len(h.pendingScope) != 0 {
		t.Fatalf("map still holds %d entries", len(h.pendingScope))
	}
}

type pendingScopeTransport struct{}

func (pendingScopeTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
		Header:     make(http.Header),
	}, nil
}

func TestPendingScopeExpiresWithoutATap(t *testing.T) {
	for _, channel := range []string{"telegram", "slack", ChannelSignal} {
		t.Run(channel, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const ttl = time.Minute
				prompts := &fakePrompts{prompt: &Prompt{ID: "p1", ExpiresAt: time.Now().Add(ttl)}}
				client := &http.Client{Transport: pendingScopeTransport{}}
				req := turn.Request{TurnID: "turn-1"}
				resp := &turn.Response{
					ConfirmationAction: "tool:exec", ConfirmationResource: "write_file",
					ConfirmationGrantable: true,
				}
				session := SessionRef{Channel: channel, ChannelID: "1", UserID: "alice"}
				var take func(string) (scopedOperation, bool)
				var size func() int
				switch channel {
				case "telegram":
					h := &TelegramHandler{
						cfg: TelegramConfig{Prompts: prompts}, log: discardLogger(),
						base: "https://telegram.invalid", client: client,
						pendingScope: make(map[string]scopedOperation),
					}
					h.sendConfirmationKeyboard(1, req, resp, session)
					take = h.takePendingScope
					size = func() int {
						h.pendingScopeMu.Lock()
						defer h.pendingScopeMu.Unlock()
						return len(h.pendingScope)
					}
				case "slack":
					h := &SlackHandler{
						cfg: SlackConfig{Prompts: prompts}, log: discardLogger(),
						api:          newSlackAPI("test", "https://slack.invalid", client),
						pendingScope: make(map[string]scopedOperation),
					}
					h.sendConfirmationBlocks(
						t.Context(),
						&slackResponder{h: h, channel: "1"},
						req,
						resp,
						session,
					)
					take = h.takePendingScope
					size = func() int {
						h.pendingScopeMu.Lock()
						defer h.pendingScopeMu.Unlock()
						return len(h.pendingScope)
					}
				case ChannelSignal:
					h := &SignalHandler{
						cfg: SignalConfig{Prompts: prompts}, log: discardLogger(),
						pendingPrompts: make(map[string]signalPending),
						pendingScope:   make(map[string]scopedOperation),
					}
					// A confirmation that cannot be sent is denied, so this one needs signal-cli.
					_, c := newSignalFake(t)
					h.setClient(c)
					h.raiseConfirmation(t.Context(), req, resp, session, signalTestACI)
					take = h.takePendingScope
					size = func() int {
						h.pendingScopeMu.Lock()
						defer h.pendingScopeMu.Unlock()
						return len(h.pendingScope)
					}
				}
				synctest.Sleep(ttl - time.Nanosecond)
				if got := size(); got != 1 {
					t.Fatalf("before expiry: %d scope entries, want 1", got)
				}
				synctest.Sleep(time.Nanosecond)
				if got := size(); got != 0 {
					t.Fatalf("after expiry without a tap: %d scope entries, want 0", got)
				}
				if _, ok := take("p1"); ok {
					t.Fatal("expired scope was available for a grant")
				}
			})
		})
	}
}
