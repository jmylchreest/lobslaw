package node

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/notify"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type prefsByUser map[string]*lobslawv1.UserPreferences

func (p prefsByUser) Get(_ context.Context, user string) (*lobslawv1.UserPreferences, error) {
	if prefs, ok := p[user]; ok {
		return prefs, nil
	}
	return nil, errors.New("not found")
}

type chatSink struct {
	mu        sync.Mutex
	delivered int
}

func (*chatSink) ChannelType() string { return "telegram" }

func (s *chatSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.delivered
}

func (s *chatSink) Deliver(context.Context, string, string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delivered++
	return nil
}

// watch_create refuses exactly what notifyCommitment could never deliver, with the real REST sink in the routing.
func TestCommitmentReachableAgreesWithDelivery(t *testing.T) {
	t.Parallel()
	svc := notify.NewService(prefsByUser{
		"bound":   {UserId: "bound", Channels: []*lobslawv1.UserChannelAddress{{Type: "telegram", Address: "111"}}},
		"unbound": {UserId: "unbound"},
	}, slog.New(slog.DiscardHandler))
	chat := &chatSink{}
	for _, sink := range []notify.Sink{&gateway.RESTSink{}, chat} {
		if err := svc.RegisterSink(sink); err != nil {
			t.Fatal(err)
		}
	}
	n := &Node{notifySvc: svc, log: slog.New(slog.DiscardHandler)}

	for _, test := range []struct {
		name, user, channel, chatID string
		reachable                   bool
	}{
		{"REST console, Telegram bound", "bound", "rest", "console-7", true},
		{"REST console, nothing bound", "unbound", "rest", "console-7", false},
		{"no channel, nothing bound", "unbound", "", "", false},
		{"Telegram chat", "unbound", "telegram", "555", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := chat.count()
			reach := n.commitmentReachable(t.Context(), test.user, test.channel, test.chatID)
			sent := n.notifyCommitment(t.Context(), &lobslawv1.AgentCommitment{Id: "w1", CreatedFor: test.user}, test.channel, test.chatID, "watch", "the fare dropped")
			if (reach == nil) != test.reachable || (sent == nil) != test.reachable {
				t.Errorf("reachable %v, delivered %v; want both %v", reach, sent, test.reachable)
			}
			if got := chat.count() - before; test.reachable != (got == 1) {
				t.Errorf("%d messages reached the chat sink; want one exactly when reachable", got)
			}
			if !test.reachable && !errors.Is(reach, errUndelivered) {
				t.Errorf("refusal %v does not name the undelivered route", reach)
			}
		})
	}
}
