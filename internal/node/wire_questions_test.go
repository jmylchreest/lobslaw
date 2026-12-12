package node

import (
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

func TestChannelQuestionJournalWiring(t *testing.T) {
	n := &Node{}
	ch := config.GatewayChannelConfig{Type: "telegram"}
	if j, err := n.channelQuestions(ch, "token"); err != nil || j != nil {
		t.Fatal("questions must default to disabled")
	}
	ch.AllowQuestions = true
	if _, err := n.channelQuestions(ch, "token"); err == nil {
		t.Fatal("opened journal without a data directory")
	}
	n.cfg.DataDir = t.TempDir()
	telegram, err := n.channelQuestions(ch, "token")
	if err != nil {
		t.Fatal(err)
	}
	q := &turn.QuestionCheckpoint{ID: "id", TurnID: "turn", Expires: time.Now().Add(time.Minute), Continuation: []byte("pending")}
	if err := telegram.Save("message", q); err != nil {
		t.Fatal(err)
	}
	ch.Type = "slack"
	slack, err := n.channelQuestions(ch, "token")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := slack.Find("message"); err != nil || got != nil {
		t.Fatal("journal crossed a channel boundary")
	}
}
