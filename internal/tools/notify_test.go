package tools

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/notify"
	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type stubNotifier struct {
	sent []notify.Notification
	err  error
}

func (s *stubNotifier) Send(_ context.Context, n notify.Notification) error {
	if s.err != nil {
		return s.err
	}
	s.sent = append(s.sent, n)
	return nil
}

func notifyTool(t *testing.T, svc Notifier) compute.BuiltinFunc {
	t.Helper()
	b := NewBuiltins()
	if err := RegisterNotifyBuiltins(b, NotifyConfig{Service: svc}); err != nil {
		t.Fatalf("register: %v", err)
	}
	fn, ok := b.Get("notify")
	if !ok {
		t.Fatal("notify is not registered")
	}
	return fn
}

// The text and the recipient both have to survive to the notifier. A
// notification delivered to the right person with the wrong words, or
// the right words to the wrong person, is worse than one that failed.
func TestNotifyPassesRecipientAndTextThrough(t *testing.T) {
	t.Parallel()

	svc := &stubNotifier{}
	fn := notifyTool(t, svc)
	if _, code, err := fn(context.Background(), map[string]string{
		"user_id": "user:alice", "text": "the build finished",
	}); err != nil || code != 0 {
		t.Fatalf("notify: code=%d err=%v", code, err)
	}
	if len(svc.sent) != 1 {
		t.Fatalf("sent %d notifications, want 1", len(svc.sent))
	}
	if svc.sent[0].UserID != "user:alice" {
		t.Errorf("UserID = %q, want user:alice", svc.sent[0].UserID)
	}
	if svc.sent[0].Body != "the build finished" {
		t.Errorf("Body = %q, want the message as written", svc.sent[0].Body)
	}
}

// Both arguments are required, and refusing is exit 2 — the model can
// fix an argument error, where exit 1 invites a retry of something
// that will fail identically.
func TestNotifyRequiresRecipientAndText(t *testing.T) {
	t.Parallel()

	svc := &stubNotifier{}
	fn := notifyTool(t, svc)
	for _, args := range []map[string]string{
		{"text": "no recipient"},
		{"user_id": "user:alice"},
		{"user_id": "", "text": ""},
	} {
		_, code, err := fn(context.Background(), args)
		if err == nil || code != 2 {
			t.Errorf("args %v were accepted (code=%d err=%v)", args, code, err)
		}
	}
	if len(svc.sent) != 0 {
		t.Errorf("%d notifications were sent despite refusal", len(svc.sent))
	}
}

// A delivery failure reaches the model rather than being swallowed.
// The agent often tells the user it has notified someone; doing that
// after a silent failure is a lie it had the information to avoid.
func TestNotifySurfacesADeliveryFailure(t *testing.T) {
	t.Parallel()

	fn := notifyTool(t, &stubNotifier{err: errors.New("no channel bound")})
	out, code, err := fn(context.Background(), map[string]string{
		"user_id": "user:alice", "text": "hello",
	})
	if err == nil && code == 0 {
		t.Errorf("a failed delivery reported success: %s", out)
	}
}

type prefsTable map[string]*lobslawv1.UserPreferences

func (p prefsTable) Get(_ context.Context, user string) (*lobslawv1.UserPreferences, error) {
	if prefs, ok := p[user]; ok {
		return prefs, nil
	}
	return nil, errors.New("not found")
}

type countingSink struct {
	channel string
	mu      sync.Mutex
	sent    int
}

func (s *countingSink) ChannelType() string { return s.channel }

func (s *countingSink) Deliver(context.Context, string, string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent++
	return nil
}

func (s *countingSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sent
}

// restSink stands in for gateway.RESTSink, which this package cannot import: it cannot dial out.
type restSink struct{}

func (restSink) ChannelType() string { return "rest" }
func (restSink) InboundOnly() bool   { return true }
func (restSink) Deliver(context.Context, string, string) error {
	return errors.New("rest sink: REST broadcast not supported")
}

// A REST turn picks user_id freely and may be anonymous, so its notify must not reach anyone's bound channels.
func TestRESTNotifyNeverReachesBoundChannels(t *testing.T) {
	t.Parallel()
	for _, recipient := range []string{"bob", ""} {
		svc := notify.NewService(prefsTable{
			"alice": {UserId: "alice", Channels: []*lobslawv1.UserChannelAddress{{Type: "telegram", Address: "111"}}},
			"bob":   {UserId: "bob", Channels: []*lobslawv1.UserChannelAddress{{Type: "telegram", Address: "222"}}},
		}, slog.New(slog.DiscardHandler))
		tg := &countingSink{channel: "telegram"}
		for _, sink := range []notify.Sink{tg, restSink{}} {
			if err := svc.RegisterSink(sink); err != nil {
				t.Fatal(err)
			}
		}
		id, _ := turn.IdentityFrom(turnAs("alice"))
		id.Channel, id.ChannelID = "rest", "console-7"
		args := map[string]string{"text": "click here"}
		if recipient != "" {
			args["user_id"] = recipient
		}
		_, code, err := notifyTool(t, svc)(turn.WithIdentity(context.Background(), id), args)
		if err == nil || code != 1 || tg.count() != 0 {
			t.Errorf("REST notify to %q: exit %d, %v, %d Telegram messages; want the REST refusal and nothing sent", recipient, code, err, tg.count())
		} else if !strings.Contains(err.Error(), "no reachable channel addresses") {
			t.Errorf("REST notify to %q: refusal should name the unbound addresses, got %v", recipient, err)
		}
	}
}

// Inbox-only delivery is a success with a warning, so the model does not resend.
func TestNotifyExternalUndeliveredReportsInboxOnly(t *testing.T) {
	t.Parallel()

	fn := notifyTool(t, &stubNotifier{err: fmt.Errorf("%w: boom", notify.ErrExternalUndelivered)})
	out, code, err := fn(context.Background(), map[string]string{
		"user_id": "user:alice", "text": "hello",
	})
	if err != nil || code != 0 {
		t.Fatalf("inbox-only delivery reported failure: code=%d err=%v", code, err)
	}
	if !strings.Contains(string(out), `"delivered":true`) || !strings.Contains(string(out), `"external_delivery":"failed"`) {
		t.Errorf("output missing the inbox-only marker: %s", out)
	}
	if !strings.Contains(string(out), "do not resend") {
		t.Errorf("output missing the do-not-resend warning: %s", out)
	}
}

// Inbox-only wins over an expiry wrapped with it, as the inbox item is already stored.
func TestNotifyInboxOnlyOutranksWrappedExpired(t *testing.T) {
	t.Parallel()

	fn := notifyTool(t, &stubNotifier{err: fmt.Errorf("%w: %w", notify.ErrExternalUndelivered, notify.ErrExpired)})
	out, code, err := fn(t.Context(), map[string]string{
		"user_id": "user:alice", "text": "hello",
	})
	if err != nil || code != 0 {
		t.Fatalf("inbox-only result reported failure: code=%d err=%v", code, err)
	}
	if !strings.Contains(string(out), `"external_delivery":"failed"`) {
		t.Errorf("inbox-only marker missing from result: %s", out)
	}
}

// A plain expiry still reports expiry, not the inbox-only success.
func TestNotifyExpiryStillReportsExpiry(t *testing.T) {
	t.Parallel()

	fn := notifyTool(t, &stubNotifier{err: fmt.Errorf("wrapped: %w", notify.ErrExpired)})
	_, code, err := fn(t.Context(), map[string]string{
		"user_id": "user:alice", "text": "hello",
	})
	if err == nil || code != 1 {
		t.Fatalf("expiry reported as success: code=%d err=%v", code, err)
	}
	if !strings.Contains(err.Error(), "expired") {
		t.Errorf("want an expiry error, got %v", err)
	}
}

// Delivery failure is fixed text, never sink detail that can quote callback URLs.
func TestNotifyUndeliveredHidesSinkDetail(t *testing.T) {
	t.Parallel()

	fn := notifyTool(t, &stubNotifier{err: fmt.Errorf(`Post "https://example.com/hook?token=secret": %w`, notify.ErrUndelivered)})
	out, code, err := fn(t.Context(), map[string]string{
		"user_id": "user:alice", "text": "hello",
	})
	if err == nil || code != 1 {
		t.Fatalf("want a delivery failure, got code=%d err=%v out=%s", code, err, out)
	}
	if !strings.Contains(err.Error(), "no channel accepted") {
		t.Errorf("want the fixed delivery-failure message, got %v", err)
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(string(out), "secret") {
		t.Errorf("callback URL leaked to the model: err=%v out=%s", err, out)
	}
	if strings.Contains(err.Error(), "try again later") {
		t.Errorf("delivery failure tells the model to retry: %v", err)
	}
}

// No notifier means no tool, rather than a tool that fails on use.
func TestNotifyWithoutAServiceRegistersNothing(t *testing.T) {
	t.Parallel()

	b := NewBuiltins()
	_ = RegisterNotifyBuiltins(b, NotifyConfig{})
	if _, ok := b.Get("notify"); ok {
		t.Error("notify registered with no service behind it")
	}
}
