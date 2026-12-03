package node

import (
	"errors"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
)

func TestChatScheduleReceiptsReflectCommittedChanges(t *testing.T) {
	n := scheduledContextNode(t, compute.NewMockProvider())
	if err := tools.RegisterCommitmentBuiltins(n.builtinsRegistry, tools.CommitmentConfig{Store: n.store, Raft: n.raft, HearthReminders: true}); err != nil {
		t.Fatal(err)
	}
	id := turn.Identity{BotID: "fern", Channel: "bot", ChannelID: "fern", TurnID: ids.New(), Principal: identity.Bot("fern"), BotOwner: identity.User("alice"), UserID: "alice"}
	ctx := turn.WithIdentity(t.Context(), id)
	create := func(name string, args map[string]string) {
		t.Helper()
		tool, ok := n.builtinsRegistry.Get(name)
		if !ok {
			t.Fatalf("missing %s", name)
		}
		if _, code, err := tool(ctx, args); code != 0 || err != nil {
			t.Fatalf("%s: code %d, %v", name, code, err)
		}
	}
	now := time.Now()
	create("commitment_create", map[string]string{"when": "1m", "reminder": "Time to stretch", "hob_chat_turn": "forged"})
	create("schedule_create", map[string]string{"name": "Weekly review", "when": "every 5m", "prompt": "Use this private prompt"})
	a := &routineAdapter{store: n.store, apply: n.raft.ApplyOrForward}
	rows, err := a.ScheduleReceipts(ctx, "user:alice", "fern")
	if err != nil || len(rows) != 2 {
		t.Fatalf("receipts: %+v, %v", rows, err)
	}
	recurring, once := rows[0], rows[1]
	assertCreatedReceipts(t, once, recurring, id.TurnID, now)
	if foreign, err := a.ScheduleReceipts(ctx, "user:bob", "fern"); err != nil || len(foreign) != 0 {
		t.Fatalf("another owner saw schedule receipts: %v, %v", foreign, err)
	}
	if err := a.CancelChatCommitment(ctx, "user:bob", "fern", once.ID); !errors.Is(err, console.ErrForbidden) {
		t.Fatalf("another owner cancelled a reminder: %v", err)
	}
	if err := a.CancelChatCommitment(ctx, "user:alice", "fern", once.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.SetRoutineEnabled(ctx, "user:alice", "fern", recurring.ID, false); err != nil {
		t.Fatal(err)
	}
	rows, err = (&routineAdapter{store: n.store}).ScheduleReceipts(ctx, "user:alice", "fern")
	if err != nil || len(rows) != 2 || rows[0].Status != "paused" || rows[0].NextRun != "" || rows[1].Status != "cancelled" || rows[1].DueAt != once.DueAt {
		t.Fatalf("reloaded receipts lost state: %+v, %v", rows, err)
	}
}

func assertCreatedReceipts(t *testing.T, once, recurring console.ScheduleReceipt, turnID string, now time.Time) {
	t.Helper()
	due, err := time.Parse(time.RFC3339Nano, once.DueAt)
	if err != nil || due.Before(now.Add(time.Minute)) || due.After(time.Now().Add(time.Minute)) || once.Kind != "once" || once.TurnID != turnID || once.Status != "pending" || once.Title != "Time to stretch" {
		t.Fatalf("one-time receipt did not reflect the saved reminder: %+v", once)
	}
	if recurring.Kind != "recurring" || recurring.TurnID != turnID || recurring.Status != "scheduled" || recurring.Title != "Weekly review" || recurring.Schedule != "CRON_TZ=UTC */5 * * * *" || recurring.NextRun == "" {
		t.Fatalf("recurring receipt did not reflect the saved schedule: %+v", recurring)
	}
}
