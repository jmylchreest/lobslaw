package calendar

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// Each dailyAgenda example in the shared fixture is rebuilt here and must match exactly.
func TestDailyAgendaContractFixture(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "src", "hearth", "contracts.fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		DailyAgenda map[string]json.RawMessage `json:"dailyAgenda"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	london, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]DailyAgenda{
		"notConfigured": NotConfiguredAgenda(),
		"noCalendars":   briefEvents(AgendaResult{Calendars: []CalendarEvents{}, Warning: noCalendarsWarning}, london),
		"partial": briefEvents(AgendaResult{Calendars: []CalendarEvents{
			{Calendar: CalendarEntry{Nickname: "Work"}, Events: []Event{{Title: "Design review", Start: EventTime{DateTime: "2026-12-09T10:00:00Z"}}}},
			{Calendar: CalendarEntry{Nickname: "Home"}, Error: "offline"},
		}}, time.UTC),
	}
	reasons := map[AgendaReason]bool{}
	for name, raw := range fixture.DailyAgenda {
		expected, ok := want[name]
		if !ok {
			t.Errorf("fixture example %q has no Go check", name)
			continue
		}
		var got DailyAgenda
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(&got); err != nil || d.Decode(new(any)) != io.EOF {
			t.Fatalf("%s: %v", name, err)
		}
		if !reflect.DeepEqual(got, expected) {
			out, _ := json.Marshal(expected)
			t.Fatalf("%s: the server returns %s", name, out)
		}
		reasons[got.Reason] = true
	}
	for name := range want {
		if _, ok := fixture.DailyAgenda[name]; !ok {
			t.Errorf("fixture has no %q example", name)
		}
	}
	for _, r := range []AgendaReason{AgendaNotConfigured, AgendaNoCalendars, AgendaPartial} {
		if !reasons[r] {
			t.Errorf("no fixture example for reason %q", r)
		}
	}
}
