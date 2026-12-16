package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestScheduleToolsLeaveSystemHandlersAlone(t *testing.T) {
	botTurn := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.Bot("flint"), BotID: "flint", BotOwner: identity.User("alice"), Shared: true})
	for _, tc := range []struct {
		handler string
		visible bool
	}{
		{"github:review-discovery", false},
		{"github:review-shadow", false},
		{ScheduleHandlerRef, true},
	} {
		t.Run(tc.handler, func(t *testing.T) {
			store := newMemoryStoreForTest(t)
			rec := &lobslawv1.ScheduledTaskRecord{Id: "sched-1", Name: "n", Owner: "bot:flint", HandlerRef: tc.handler, Schedule: "@every 15m", Enabled: true, Params: map[string]string{"requested_by": "user:alice"}}
			raw, err := proto.Marshal(rec)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Put(memory.BucketScheduledTasks, rec.Id, raw); err != nil {
				t.Fatal(err)
			}
			raft := &fakeApplier{}

			_, _, getErr := newScheduleGetHandler(store)(botTurn, map[string]string{"id": rec.Id})
			list, _, err := newScheduleListHandler(store)(botTurn, nil)
			if err != nil {
				t.Fatal(err)
			}
			var listed struct{ Count int }
			if err := json.Unmarshal(list, &listed); err != nil {
				t.Fatal(err)
			}
			_, code, delErr := newScheduleDeleteHandler(store, raft)(botTurn, map[string]string{"id": rec.Id})

			if tc.visible {
				if getErr != nil || listed.Count != 1 || delErr != nil || len(raft.entries) != 1 {
					t.Fatalf("own agent-turn routine hidden or undeletable: get=%v listed=%d delete=%v entries=%d", getErr, listed.Count, delErr, len(raft.entries))
				}
				return
			}
			if getErr == nil || !strings.Contains(getErr.Error(), "not found") {
				t.Errorf("schedule_get revealed a system schedule: %v", getErr)
			}
			if listed.Count != 0 {
				t.Errorf("schedule_list showed %d system schedules", listed.Count)
			}
			if delErr == nil || code != 2 || !strings.Contains(delErr.Error(), `task "sched-1" not found`) {
				t.Errorf("schedule_delete = code %d err %v, want the not-found answer", code, delErr)
			}
			if len(raft.entries) != 0 {
				t.Errorf("schedule_delete proposed %d raft entries for a system schedule", len(raft.entries))
			}
		})
	}
}
