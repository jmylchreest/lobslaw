package hearth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestScheduleEditAndDeleteHTTP(t *testing.T) {
	s := timezoneService(t)
	code, body := postSchedule(t, s, "schedules", `{"title":"Morning","outcome":"Check","bot":"fern","cadence":"daily","time":"08:00","timezone":"UTC"}`)
	if code != 200 {
		t.Fatalf("create: %d %s", code, body)
	}
	var made Schedule
	if err := json.Unmarshal(body, &made); err != nil {
		t.Fatal(err)
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Schedules[made.ID].History = []ScheduleRun{{At: time.Now(), Outcome: "queued"}}
		w.Schedules[made.ID].Paused = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	edit := `{"action":"edit","title":"Bins","outcome":"Put the bins out","bot":"pip","cadence":"weekly","time":"09:00","timezone":"Europe/London"}`
	code, body = postSchedule(t, s, "schedules/"+made.ID, edit)
	if code != 200 {
		t.Fatalf("edit: %d %s", code, body)
	}
	snap, _ := timezoneSnapshot(t, s, testOwner)
	got := snap.Schedules[0]
	if got.ID != made.ID || got.Title != "Bins" || got.Outcome != "Put the bins out" || got.Bot != "pip" || got.Cadence != CadenceWeekly || got.Time != "09:00" || got.Timezone != "Europe/London" || len(got.History) != 1 || !got.Paused || got.Next.IsZero() {
		t.Fatalf("saved: %+v", got)
	}
	for _, action := range []string{edit, `{"action":"delete"}`} {
		w := httptest.NewRecorder()
		s.Serve(w, httptest.NewRequest(http.MethodPost, "/v1/hearth/schedules/"+made.ID, strings.NewReader(action)).WithContext(t.Context()), "user:other")
		if w.Code != 404 {
			t.Fatalf("foreign write: %d %s", w.Code, w.Body)
		}
	}
	code, _ = postSchedule(t, s, "schedules/"+made.ID, strings.Replace(edit, "09:00", "25:00", 1))
	if code == 200 {
		t.Fatal("invalid timing accepted")
	}
	code, body = postSchedule(t, s, "schedules/"+made.ID, `{"action":"delete"}`)
	if code != 200 {
		t.Fatalf("delete: %d %s", code, body)
	}
	snap, _ = timezoneSnapshot(t, s, testOwner)
	if len(snap.Schedules) != 0 {
		t.Fatal("deleted schedule retained")
	}
}
