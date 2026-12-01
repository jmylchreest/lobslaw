package tools

import (
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestCommitmentCreateHobReminder(t *testing.T) {
	for _, tc := range []struct {
		name, channel, prompt string
		enabled, want         bool
	}{
		{name: "owned bot", channel: "bot", enabled: true, want: true},
		{name: "disabled", channel: "bot"},
		{name: "wrong channel", channel: "telegram", enabled: true},
		{name: "mixed prompt and reminder", channel: "bot", prompt: "Do work", enabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var proposer fakeApplier
			ctx := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.Bot("fern"), BotID: "fern", BotOwner: identity.User("alice"), UserID: "alice", Channel: tc.channel, ChannelID: "fern"})
			start := time.Now()
			_, code, err := newCommitmentCreateHandler(&proposer, tc.enabled)(ctx, map[string]string{"when": "1m", "reminder": "Time to stretch.", "prompt": tc.prompt, "user_id": "mallory", "chat_id": "other"})
			if !tc.want {
				if err == nil || code == 0 || len(proposer.entries) != 0 {
					t.Fatal("invalid reminder was persisted")
				}
				return
			}
			if err != nil || code != 0 || len(proposer.entries) != 1 {
				t.Fatalf("reminder rejected: %d, %v", code, err)
			}
			e := proposer.entries[0]
			c := e.GetCommitment()
			if e.Op != pb.LogOp_LOG_OP_PUT || c.GetId() == "" || c.Id != e.Id || c.Owner != "bot:fern" || c.CreatedFor != "alice" || c.Status != "pending" || c.Trigger != "time" || c.HandlerRef != CommitmentHandlerRef {
				t.Fatalf("wrong persisted commitment: %v", e)
			}
			if c.Params["reminder"] != "Time to stretch." || c.Params["channel"] != "bot" || c.Params["chat_id"] != "fern" || c.Params["user_id"] != "alice" || c.DueAt.AsTime().Before(start.Add(time.Minute)) || c.DueAt.AsTime().After(time.Now().Add(time.Minute)) {
				t.Fatalf("wrong reminder context or due time: %v", c)
			}
		})
	}
}
