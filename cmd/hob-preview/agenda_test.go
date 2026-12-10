package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/google/calendar"
)

func TestSampleDailyAgendaIsNotConfigured(t *testing.T) {
	w := httptest.NewRecorder()
	sampleDailyAgenda(w, httptest.NewRequest(http.MethodGet, "/v1/hearth/daily-agenda?timezone=Europe%2FLondon", nil))
	var got calendar.DailyAgenda
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}
	if !reflect.DeepEqual(got, calendar.NotConfiguredAgenda()) || got.Events == nil || got.Complete || got.Reason != calendar.AgendaNotConfigured {
		t.Fatalf("sample agenda %+v differs from a node without calendar", got)
	}
	if w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("daily agenda response must not be cached")
	}
}
