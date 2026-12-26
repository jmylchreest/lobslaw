package hearth

import (
	"context"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestRoutineHistoryProjectsKeptOwnerEvidence(t *testing.T) {
	due := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	s := historySchedule(t, due)
	err := s.edit(testOwner, func(w *workspace) error {
		w.Schedules["daily"].History = []ScheduleRun{{At: due, Outcome: "Queued", Job: "kept"}, {At: due.Add(-time.Hour), Outcome: "Queued", Job: "gone"}}
		w.Jobs["kept"] = &Job{ID: "kept", Origin: "schedule:daily", State: "waiting", Task: "approval", Delivery: "delivery"}
		w.Deliveries["delivery"] = &Delivery{ID: "delivery", Job: "kept"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reader, ok := any(s).(interface {
		RoutineHistory(context.Context, string) ([]types.RoutineHistory, error)
	})
	if !ok {
		t.Fatal("routine history is unavailable")
	}
	rows, err := reader.RoutineHistory(t.Context(), testOwner)
	if err != nil || len(rows) != 1 {
		t.Fatalf("history: %v %v", rows, err)
	}
	h := rows[0].History
	if rows[0].Owner != testOwner || rows[0].Source != "hearth" || h[0].Job != "kept" || h[0].Task != "approval" || h[0].Execution != "waiting" || h[0].Delivery != "stored in Inbox" || h[1].Job != "gone" || h[1].Execution != "unknown" || h[1].Delivery != "unknown" {
		t.Fatalf("projection: %+v", rows)
	}
	foreign, err := reader.RoutineHistory(t.Context(), "user:other")
	if err != nil || len(foreign) != 0 {
		t.Fatal("foreign history exposed")
	}
}
