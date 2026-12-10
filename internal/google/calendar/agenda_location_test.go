package calendar

import (
	"testing"
	"time"
)

// An unsaved workspace zone arrives empty, so the brief reads its day in UTC.
func TestAgendaLocationReadsNoTimezoneAsUTC(t *testing.T) {
	for zone, want := range map[string]*time.Location{"": time.UTC, "UTC": time.UTC, "Local": time.UTC, "Mars/Olympus": time.UTC} {
		if got := agendaLocation(zone); got.String() != want.String() {
			t.Fatalf("agendaLocation(%q) = %v, want %v", zone, got, want)
		}
	}
	if got := agendaLocation("Europe/London"); got.String() != "Europe/London" {
		t.Fatalf("agendaLocation kept %v", got)
	}
}
