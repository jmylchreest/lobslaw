package node

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/notify"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type failingSink struct{}

func (failingSink) ChannelType() string { return "slack" }
func (failingSink) Deliver(context.Context, string, string) error {
	return errors.New("slack unavailable")
}

type slackPrefs struct{ bound bool }

func (p slackPrefs) Get(context.Context, string) (*pb.UserPreferences, error) {
	if !p.bound {
		return &pb.UserPreferences{}, nil
	}
	return &pb.UserPreferences{Channels: []*pb.UserChannelAddress{{Type: "slack", Address: "U1"}}}, nil
}

// failingPrefs stands in for a prefs store outage; only the error shape matters.
type failingPrefs struct{ err error }

func (p failingPrefs) Get(context.Context, string) (*pb.UserPreferences, error) {
	return nil, p.err
}

func TestBotNotifyReportsInboxOnlyWhenExternalDeliveryFails(t *testing.T) {
	calls, forbidden := 0, 0
	n, _ := bootTeamTaskNode(t, auditTaskConfig(t), compute.NewMockProvider(), &calls, &forbidden)
	if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	for _, bound := range []bool{true, false} {
		fallback := notify.NewService(slackPrefs{bound: bound}, nil)
		if err := fallback.RegisterSink(failingSink{}); err != nil {
			t.Fatal(err)
		}
		err := (botNotifier{n: n, fallback: fallback}).Send(t.Context(), notify.Notification{BotID: "worker", UserID: "alice", Body: "backup failed"})
		if bound && !errors.Is(err, notify.ErrExternalUndelivered) {
			t.Fatalf("failed Slack delivery reported as %v", err)
		}
		if !bound && err != nil {
			t.Fatalf("no bound channel should leave the inbox as the delivery: %v", err)
		}
	}
}

// With the real prefs store, a user with no prefs row is unbound, so the inbox item is the delivery.
func TestBotNotifyRealPrefsMissingRowIsUnbound(t *testing.T) {
	calls, forbidden := 0, 0
	n, _ := bootTeamTaskNode(t, auditTaskConfig(t), compute.NewMockProvider(), &calls, &forbidden)
	if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	waitForSeededPrefs(t, n, "alice")
	if err := n.userPrefsSvc.Delete(t.Context(), "alice"); err != nil {
		t.Fatal(err)
	}
	fallback := notify.NewService(n.userPrefsSvc, nil)
	if err := fallback.RegisterSink(failingSink{}); err != nil {
		t.Fatal(err)
	}
	bot := botNotifier{n: n, fallback: fallback}
	if err := bot.Send(t.Context(), notify.Notification{BotID: "worker", UserID: "alice", Body: "no row"}); err != nil {
		t.Fatalf("missing prefs row should mean no channel bound, got %v", err)
	}
	if err := n.userPrefsSvc.Put(t.Context(), &pb.UserPreferences{
		UserId:   "alice",
		Channels: []*pb.UserChannelAddress{{Type: "slack", Address: "U1"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := bot.Send(t.Context(), notify.Notification{BotID: "worker", UserID: "alice", Body: "bound"}); !errors.Is(err, notify.ErrExternalUndelivered) {
		t.Fatalf("bound channel with a failing sink should be inbox-only, got %v", err)
	}
}

// A Hob turn from a sinkless channel never attempted delivery, so the inbox item is the delivery.
func TestBotNotifySinklessOriginatorKeepsInboxDelivery(t *testing.T) {
	calls, forbidden := 0, 0
	n, _ := bootTeamTaskNode(t, auditTaskConfig(t), compute.NewMockProvider(), &calls, &forbidden)
	if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	waitForSeededPrefs(t, n, "alice")
	if err := n.userPrefsSvc.Put(t.Context(), &pb.UserPreferences{
		UserId:   "alice",
		Channels: []*pb.UserChannelAddress{{Type: "slack", Address: "U1"}},
	}); err != nil {
		t.Fatal(err)
	}
	fallback := notify.NewService(n.userPrefsSvc, nil)
	if err := fallback.RegisterSink(failingSink{}); err != nil {
		t.Fatal(err)
	}
	// The slack binding is the decoy: originator channel "bot" has no sink, so nothing is delivered.
	err := (botNotifier{n: n, fallback: fallback}).Send(t.Context(), notify.Notification{
		BotID: "worker", UserID: "alice", Body: "console turn",
		OriginatorChannel: "bot", OriginatorID: "worker",
	})
	if err != nil {
		t.Fatalf("sinkless originator channel should leave the inbox as the delivery: %v", err)
	}
}

// An inbound-only sink models REST: it can receive but never dial out.
type inboundOnlyRestSink struct{ calls int }

func (s *inboundOnlyRestSink) ChannelType() string { return "rest" }
func (s *inboundOnlyRestSink) InboundOnly() bool   { return true }
func (s *inboundOnlyRestSink) Deliver(context.Context, string, string) error {
	s.calls++
	return errors.New("rest channel cannot dial out")
}

// A turn from an inbound-only channel has no outbound reply path, so the inbox item is the delivery.
func TestBotNotifyInboundOnlyOriginatorKeepsInboxDelivery(t *testing.T) {
	calls, forbidden := 0, 0
	n, _ := bootTeamTaskNode(t, auditTaskConfig(t), compute.NewMockProvider(), &calls, &forbidden)
	if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	waitForSeededPrefs(t, n, "alice")
	if err := n.userPrefsSvc.Put(t.Context(), &pb.UserPreferences{
		UserId:   "alice",
		Channels: []*pb.UserChannelAddress{{Type: "rest", Address: "console-7"}},
	}); err != nil {
		t.Fatal(err)
	}
	rest := &inboundOnlyRestSink{}
	fallback := notify.NewService(n.userPrefsSvc, nil)
	if err := fallback.RegisterSink(rest); err != nil {
		t.Fatal(err)
	}
	err := (botNotifier{n: n, fallback: fallback}).Send(t.Context(), notify.Notification{
		BotID: "worker", UserID: "alice", Body: "console turn",
		OriginatorChannel: "rest", OriginatorID: "console-7",
	})
	if err != nil {
		t.Fatalf("inbound-only originator should leave the inbox as the delivery: %v", err)
	}
	if rest.calls != 0 {
		t.Fatalf("inbound-only sink got %d deliveries; nothing should ring on REST", rest.calls)
	}
}

// A prefs store outage may hide a bound channel, so the journaled inbox item stands but the caller is warned.
func TestBotNotifyPrefsOutageWarnsInboxOnly(t *testing.T) {
	calls, forbidden := 0, 0
	n, _ := bootTeamTaskNode(t, auditTaskConfig(t), compute.NewMockProvider(), &calls, &forbidden)
	if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	fallback := notify.NewService(failingPrefs{err: errors.New("raft read failed")}, nil)
	err := (botNotifier{n: n, fallback: fallback}).Send(t.Context(), notify.Notification{BotID: "worker", UserID: "alice", Body: "hub down"})
	if !errors.Is(err, notify.ErrExternalUndelivered) {
		t.Fatalf("prefs outage should warn that only the inbox holds the message, got %v", err)
	}
}

// waitForSeededPrefs waits for boot's one-off prefs seed, so a later Delete isn't undone.
func waitForSeededPrefs(t *testing.T, n *Node, userID string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, err := n.userPrefsSvc.Get(t.Context(), userID)
		switch {
		case err == nil:
			return
		case errors.Is(err, types.ErrNotFound):
			if time.Now().After(deadline) {
				t.Fatalf("boot seeder never wrote prefs for %q", userID)
			}
		default:
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
