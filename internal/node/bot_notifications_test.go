package node

import (
	"context"
	"errors"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/notify"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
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
