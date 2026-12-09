package gateway

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestWorkAudienceChannelResume(t *testing.T) {
	for _, channel := range []string{"telegram", "slack", ChannelSignal} {
		for _, saved := range []*bool{nil, new(false), new(true)} {
			for _, originShared := range []bool{true, false} {
				// Signal answers direct messages only.
				if channel == ChannelSignal && originShared {
					continue
				}
				name := "unknown"
				if saved != nil {
					name = fmt.Sprint(*saved)
				}
				t.Run(fmt.Sprintf("%s/saved=%s/origin=%v", channel, name, originShared), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						cont, err := continuationFromProto(&pb.Continuation{SharedConversation: saved, Messages: []*pb.SessionMessage{{Role: "user", Content: "Read PRs"}}}, turn.BudgetCaps{})
						if err != nil {
							t.Fatal(err)
						}
						called := false
						runner := continuationRunner{resume: func(_ context.Context, req turn.Request, messages []turn.Message) (*turn.Response, error) {
							called = true
							want := originShared || (saved != nil && *saved)
							if req.SharedConversation != want {
								t.Errorf("resumed shared=%v, want %v", req.SharedConversation, want)
							}
							return &turn.Response{Reply: "done", Messages: messages, TurnStartIndex: len(messages)}, nil
						}}
						channelID := "555"
						sessionID := channelID
						if originShared {
							channelID = "-555"
							sessionID = channelID
						}
						switch channel {
						case "slack":
							channelID = "D1"
							if originShared {
								channelID = "C1"
							}
							sessionID = channelID + "/123.45"
						case ChannelSignal:
							channelID = signalTestACI
							sessionID = channelID
						}
						prompt := &Prompt{ID: "prompt", TurnID: "turn", ChannelID: channelID, SessionID: sessionID, RaisedFor: "alice", Continuation: cont}
						gate := NewTurnGate(QueueSerial, time.Second, discardLogger())
						conv := newConversationLog(newFakeSessionStore(), nil, ConversationConfig{}, discardLogger())
						channelResumeForTest(channel, gate, conv, runner, prompt)()
						if !called {
							t.Fatal("channel did not resume")
						}
					})
				})
			}
		}
	}
}
