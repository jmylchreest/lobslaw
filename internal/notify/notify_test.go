package notify

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type fakeSink struct {
	channelType string
	mu          sync.Mutex
	delivered   []deliveredCall
	err         error
}

type deliveredCall struct {
	address string
	body    string
}

func (f *fakeSink) ChannelType() string { return f.channelType }
func (f *fakeSink) Deliver(_ context.Context, address, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.delivered = append(f.delivered, deliveredCall{address: address, body: body})
	return nil
}

func (f *fakeSink) calls() []deliveredCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]deliveredCall, len(f.delivered))
	copy(out, f.delivered)
	return out
}

type stubPrefs struct {
	records map[string]*lobslawv1.UserPreferences
}

func (s *stubPrefs) Get(_ context.Context, userID string) (*lobslawv1.UserPreferences, error) {
	p, ok := s.records[userID]
	if !ok {
		return nil, errors.New("not found")
	}
	return p, nil
}

func TestSendBroadcastsToEveryBoundChannel(t *testing.T) {
	t.Parallel()
	prefs := &stubPrefs{records: map[string]*lobslawv1.UserPreferences{
		"alice": {
			UserId: "alice",
			Channels: []*lobslawv1.UserChannelAddress{
				{Type: "telegram", Address: "111"},
				{Type: "rest", Address: "alice@example.com"},
			},
		},
	}}
	tg := &fakeSink{channelType: "telegram"}
	rest := &fakeSink{channelType: "rest"}
	svc := NewService(prefs, nil)
	_ = svc.RegisterSink(tg)
	_ = svc.RegisterSink(rest)

	err := svc.Send(context.Background(), Notification{
		UserID: "alice",
		Body:   "hello",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(tg.calls()) != 1 || tg.calls()[0].address != "111" || tg.calls()[0].body != "hello" {
		t.Errorf("telegram delivery wrong: %+v", tg.calls())
	}
	if len(rest.calls()) != 1 || rest.calls()[0].address != "alice@example.com" {
		t.Errorf("rest delivery wrong: %+v", rest.calls())
	}
}

func TestDurableTelegramOutboxSuppressesLegacyDuplicate(t *testing.T) {
	prefs := &stubPrefs{records: map[string]*lobslawv1.UserPreferences{"alice": {UserId: "alice", Channels: []*lobslawv1.UserChannelAddress{{Type: "telegram", Address: "42"}, {Type: "slack", Address: "dm"}}}}}
	tg, slack := &fakeSink{channelType: "telegram"}, &fakeSink{channelType: "slack"}
	svc := NewService(prefs, nil)
	_ = svc.RegisterSink(tg)
	_ = svc.RegisterSink(slack)
	if err := svc.Send(t.Context(), Notification{UserID: "alice", Body: "outcome", SkipChannels: []string{"telegram"}}); err != nil {
		t.Fatal(err)
	}
	if len(tg.calls()) != 0 || len(slack.calls()) != 1 {
		t.Fatal("durable routing duplicated Telegram or suppressed another channel")
	}
	if err := svc.Send(t.Context(), Notification{UserID: "alice", Body: "outcome", OriginatorChannel: "telegram", SkipChannels: []string{"telegram"}}); !errors.Is(err, ErrUserUnbound) {
		t.Fatal("originator bypassed durable Telegram routing")
	}
}

func TestSendOriginatorOnlyDeliversOnThatChannel(t *testing.T) {
	t.Parallel()
	prefs := &stubPrefs{records: map[string]*lobslawv1.UserPreferences{
		"alice": {
			UserId: "alice",
			Channels: []*lobslawv1.UserChannelAddress{
				{Type: "telegram", Address: "111"},
				{Type: "rest", Address: "alice@example.com"},
			},
		},
	}}
	tg := &fakeSink{channelType: "telegram"}
	rest := &fakeSink{channelType: "rest"}
	svc := NewService(prefs, nil)
	_ = svc.RegisterSink(tg)
	_ = svc.RegisterSink(rest)

	err := svc.Send(context.Background(), Notification{
		UserID:            "alice",
		Body:              "reply",
		OriginatorChannel: "rest",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tg.calls()) != 0 {
		t.Errorf("telegram should NOT receive reply (originator was rest); got %+v", tg.calls())
	}
	if len(rest.calls()) != 1 {
		t.Errorf("rest should receive exactly one delivery; got %d", len(rest.calls()))
	}
}

func TestSendOriginatorFallsBackToOriginatorID(t *testing.T) {
	t.Parallel()
	// User has no prefs binding for telegram, but the inbound
	// message's OriginatorID is the chat_id we should reply to.
	prefs := &stubPrefs{records: map[string]*lobslawv1.UserPreferences{
		"alice": {UserId: "alice", Channels: nil},
	}}
	tg := &fakeSink{channelType: "telegram"}
	svc := NewService(prefs, nil)
	_ = svc.RegisterSink(tg)
	err := svc.Send(context.Background(), Notification{
		UserID:            "alice",
		Body:              "reply",
		OriginatorChannel: "telegram",
		OriginatorID:      "697225",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tg.calls()) != 1 || tg.calls()[0].address != "697225" {
		t.Errorf("expected fallback delivery to OriginatorID 697225; got %+v", tg.calls())
	}
}

func TestSendDropsExpired(t *testing.T) {
	t.Parallel()
	svc := NewService(&stubPrefs{}, nil)
	_ = svc.RegisterSink(&fakeSink{channelType: "telegram"})
	err := svc.Send(context.Background(), Notification{
		UserID:    "alice",
		Body:      "stale",
		ExpiresAt: time.Now().Add(-time.Minute),
	})
	if !errors.Is(err, ErrExpired) {
		t.Errorf("expected ErrExpired; got %v", err)
	}
}

func TestSendBroadcastErrorsWhenNoChannelsBound(t *testing.T) {
	t.Parallel()
	prefs := &stubPrefs{records: map[string]*lobslawv1.UserPreferences{
		"alice": {UserId: "alice"},
	}}
	svc := NewService(prefs, nil)
	_ = svc.RegisterSink(&fakeSink{channelType: "telegram"})
	err := svc.Send(context.Background(), Notification{UserID: "alice", Body: "hi"})
	if !errors.Is(err, ErrUserUnbound) {
		t.Errorf("expected ErrUserUnbound; got %v", err)
	}
}

func TestSendBroadcastFailsDistinctFromUnbound(t *testing.T) {
	t.Parallel()
	prefs := &stubPrefs{records: map[string]*lobslawv1.UserPreferences{
		"alice": {UserId: "alice", Channels: []*lobslawv1.UserChannelAddress{{Type: "telegram", Address: "111"}}},
	}}
	svc := NewService(prefs, nil)
	_ = svc.RegisterSink(&fakeSink{channelType: "telegram", err: errors.New("telegram unreachable")})
	err := svc.Send(context.Background(), Notification{UserID: "alice", Body: "hi"})
	if errors.Is(err, ErrUserUnbound) {
		t.Errorf("failed delivery should not surface as ErrUserUnbound: %v", err)
	}
	if err == nil || !strings.Contains(err.Error(), "telegram unreachable") {
		t.Errorf("expected error containing the sink's failure text; got %v", err)
	}
}

func TestSendBroadcastSkipsUnregisteredChannelTypes(t *testing.T) {
	t.Parallel()
	prefs := &stubPrefs{records: map[string]*lobslawv1.UserPreferences{
		"alice": {
			UserId: "alice",
			Channels: []*lobslawv1.UserChannelAddress{
				{Type: "telegram", Address: "111"},
				{Type: "slack", Address: "U-alice"}, // no slack sink registered
			},
		},
	}}
	tg := &fakeSink{channelType: "telegram"}
	svc := NewService(prefs, nil)
	_ = svc.RegisterSink(tg)
	err := svc.Send(context.Background(), Notification{UserID: "alice", Body: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if len(tg.calls()) != 1 {
		t.Error("telegram should still receive delivery despite slack having no sink")
	}
}

func TestSendBroadcastSurvivesPartialFailure(t *testing.T) {
	t.Parallel()
	prefs := &stubPrefs{records: map[string]*lobslawv1.UserPreferences{
		"alice": {
			UserId: "alice",
			Channels: []*lobslawv1.UserChannelAddress{
				{Type: "telegram", Address: "111"},
				{Type: "rest", Address: "alice@example.com"},
			},
		},
	}}
	tg := &fakeSink{channelType: "telegram"}
	rest := &fakeSink{channelType: "rest", err: errors.New("REST is down")}
	svc := NewService(prefs, nil)
	_ = svc.RegisterSink(tg)
	_ = svc.RegisterSink(rest)
	err := svc.Send(context.Background(), Notification{UserID: "alice", Body: "hi"})
	if err != nil {
		t.Errorf("partial-success broadcast should not error: %v", err)
	}
	if len(tg.calls()) != 1 {
		t.Error("telegram should receive delivery even though rest failed")
	}
}

func TestRegisterSinkRejectsBadInput(t *testing.T) {
	t.Parallel()
	svc := NewService(&stubPrefs{}, nil)
	if err := svc.RegisterSink(nil); err == nil {
		t.Error("nil sink should error")
	}
	if err := svc.RegisterSink(&fakeSink{channelType: ""}); err == nil {
		t.Error("empty channel type should error")
	}
}

func TestSendRejectsEmptyUserOrBody(t *testing.T) {
	t.Parallel()
	svc := NewService(&stubPrefs{}, nil)
	if err := svc.Send(context.Background(), Notification{Body: "hi"}); err == nil {
		t.Error("empty user_id should error")
	}
	if err := svc.Send(context.Background(), Notification{UserID: "alice"}); err == nil {
		t.Error("empty body should error")
	}
}

// Reachable answers what Send would do, so a caller can refuse work whose result could never be delivered.
func TestReachableFollowsSendRoutingWithoutDelivering(t *testing.T) {
	t.Parallel()
	prefs := &stubPrefs{records: map[string]*lobslawv1.UserPreferences{
		"bound":   {UserId: "bound", Channels: []*lobslawv1.UserChannelAddress{{Type: "telegram", Address: "111"}}},
		"unbound": {UserId: "unbound"},
	}}
	tg := &fakeSink{channelType: "telegram"}
	svc := NewService(prefs, nil)
	_ = svc.RegisterSink(tg)

	for _, test := range []struct {
		name      string
		n         Notification
		reachable bool
	}{
		{"bound user, no originator", Notification{UserID: "bound"}, true},
		{"unbound user, no originator", Notification{UserID: "unbound"}, false},
		{"originator with a sink and chat id", Notification{UserID: "unbound", OriginatorChannel: "telegram", OriginatorID: "222"}, true},
		{"originator with no sink", Notification{UserID: "bound", OriginatorChannel: "console", OriginatorID: "alice"}, false},
		{"unknown user", Notification{UserID: "ghost"}, false},
	} {
		err := svc.Reachable(context.Background(), test.n)
		if (err == nil) != test.reachable {
			t.Errorf("%s: Reachable = %v, want reachable %v", test.name, err, test.reachable)
		}
		test.n.Body = "probe"
		if sent := svc.Send(context.Background(), test.n); (sent == nil) != test.reachable {
			t.Errorf("%s: Send = %v disagrees with Reachable", test.name, sent)
		}
	}
	if got := len(tg.calls()); got != 2 {
		t.Errorf("%d deliveries; Reachable must not deliver, so only the two reachable Sends should", got)
	}
}

type inboundSink struct{ fakeSink }

func (*inboundSink) InboundOnly() bool { return true }

// A turn that arrived over REST cannot be answered later on REST; the user's bound channels are where it goes.
func TestInboundOnlyOriginatorFallsBackToBoundChannels(t *testing.T) {
	t.Parallel()
	prefs := &stubPrefs{records: map[string]*lobslawv1.UserPreferences{
		"bound":   {UserId: "bound", Channels: []*lobslawv1.UserChannelAddress{{Type: "telegram", Address: "111"}, {Type: "rest", Address: "x"}}},
		"unbound": {UserId: "unbound", Channels: []*lobslawv1.UserChannelAddress{{Type: "rest", Address: "x"}}},
	}}
	tg, rest := &fakeSink{channelType: "telegram"}, &inboundSink{fakeSink{channelType: "rest"}}
	svc := NewService(prefs, nil)
	_ = svc.RegisterSink(tg)
	_ = svc.RegisterSink(rest)

	// Without the opt-in the originator is answered as before, so a model-chosen recipient rings nothing new.
	plain := Notification{UserID: "bound", Body: "hello", OriginatorChannel: "rest", OriginatorID: "console-7"}
	if err := svc.Reachable(context.Background(), plain); err != nil {
		t.Fatal(err)
	}
	if err := svc.Send(context.Background(), plain); err != nil {
		t.Fatal(err)
	}
	if len(tg.calls()) != 0 || len(rest.calls()) != 1 || rest.calls()[0].address != "x" {
		t.Fatalf("without FallbackToBound: telegram %+v, rest %+v; want only the originator", tg.calls(), rest.calls())
	}
	rest.delivered = nil

	fromREST := Notification{UserID: "bound", Body: "fare dropped", OriginatorChannel: "rest", OriginatorID: "console-7", FallbackToBound: true}
	if err := svc.Reachable(context.Background(), fromREST); err != nil {
		t.Fatalf("a REST user with a bound Telegram chat is unreachable: %v", err)
	}
	if err := svc.Send(context.Background(), fromREST); err != nil {
		t.Fatal(err)
	}
	if got := tg.calls(); len(got) != 1 || got[0].address != "111" || len(rest.calls()) != 0 {
		t.Errorf("delivered telegram %+v, rest %+v; want only the bound Telegram chat", got, rest.calls())
	}

	fromREST.UserID = "unbound"
	if err := svc.Reachable(context.Background(), fromREST); !errors.Is(err, ErrUserUnbound) {
		t.Errorf("a REST user bound to nothing that dials out: Reachable = %v", err)
	}
	if err := svc.Send(context.Background(), fromREST); !errors.Is(err, ErrUserUnbound) || len(rest.calls()) != 0 {
		t.Errorf("Send = %v, rest deliveries %d; want unbound and nothing attempted on REST", err, len(rest.calls()))
	}
}

func TestFallbackUsesBoundChannelsWhenOriginatorUnavailable(t *testing.T) {
	t.Parallel()
	svc := NewService(&stubPrefs{records: map[string]*lobslawv1.UserPreferences{
		"alice": {UserId: "alice", Channels: []*lobslawv1.UserChannelAddress{{Type: "callback", Address: "https://example.com/notify"}}},
	}}, nil)
	callback := &fakeSink{channelType: "callback"}
	if err := svc.RegisterSink(callback); err != nil {
		t.Fatal(err)
	}
	n := Notification{UserID: "alice", Body: "fare changed", OriginatorChannel: "slack", OriginatorID: "chat", FallbackToBound: true}
	if err := svc.Reachable(t.Context(), n); err != nil {
		t.Fatalf("bound callback was unreachable without the originator sink: %v", err)
	}
	if err := svc.Send(t.Context(), n); err != nil || len(callback.calls()) != 1 {
		t.Fatalf("bound callback did not receive the update: %v calls=%v", err, callback.calls())
	}
	n.FallbackToBound = false
	if err := svc.Reachable(t.Context(), n); err == nil {
		t.Fatal("ordinary originator delivery gained broadcast authority")
	}
}
