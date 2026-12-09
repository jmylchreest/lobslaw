package main

import (
	"encoding/json"
	"net/http"

	"github.com/jmylchreest/lobslaw/internal/google/calendar"
)

// sampleDailyAgenda answers like a node without calendar, so the sample shows "Connect calendar".
func sampleDailyAgenda(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	_ = json.NewEncoder(w).Encode(calendar.NotConfiguredAgenda())
}
