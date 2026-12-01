package hearth

import (
	"context"
	"encoding/base64"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestChatReportKeepsOwnerAuthorAndVersion(t *testing.T) {
	s, err := Open(t.TempDir(), SampleOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.edit("user:james", func(w *workspace) error {
		w.Artifacts["report"] = &Artifact{Bot: "fern", Title: "Compare plans", Versions: []Version{{Number: 1, Text: "Original findings"}, {Number: 2, Text: "Revised findings"}}, Shares: map[string]int{"user:reviewer": 1}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ref := types.ReportReference{ID: "report", Version: 1}
	got, err := s.ChatReport("user:james", "fern", ref)
	if err != nil || !strings.Contains(got, "Original findings") || strings.Contains(got, "Revised findings") {
		t.Fatalf("wrong version: %q, %v", got, err)
	}
	for _, tc := range []struct {
		owner, bot string
		version    int
	}{{"user:reviewer", "fern", 1}, {"user:james", "pip", 1}, {"user:james", "fern", 3}} {
		if _, err := s.ChatReport(tc.owner, tc.bot, types.ReportReference{ID: ref.ID, Version: tc.version}); err == nil {
			t.Fatalf("unexpected report access: %+v", tc)
		}
	}
}

func TestDeliveryAttachmentSurvivesRestartAndNeedsGrant(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, SampleOptions())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	want := "name,status\nfern,done\n"
	id, err := s.PostDelivery(ctx, "user:james", "fern", "hollow", "turn-test", "Status", "Report ready", "status.csv", base64.StdEncoding.EncodeToString([]byte(want)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostDelivery(ctx, "user:james", "fern", "hollow", "turn-test", "Duplicate", "Do not replace", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.edit("user:james", func(w *workspace) error { w.Deliveries[id].Archived = true; return nil }); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(filepath.Join(dir, "workspace.enc"))
	if err != nil || strings.Contains(string(stored), want) || strings.Contains(string(stored), "turn-test") {
		t.Fatalf("workspace not encrypted: %v", err)
	}
	s, err = Open(dir, SampleOptions())
	if err != nil {
		t.Fatal(err)
	}
	get := func(who, path string) (int, string) {
		r := httptest.NewRecorder()
		s.Serve(r, httptest.NewRequest("GET", "/v1/hearth/"+path, nil), who)
		return r.Code, r.Body.String()
	}
	if status, got := get("user:james", "artifacts/"+id+"/1/csv"); status != 200 || got != want {
		t.Fatalf("archived file lost: %d %q", status, got)
	}
	if code, _ := get("user:reviewer", "shared/"+id+"/1/csv"); code != 404 {
		t.Fatalf("shared without grant: %d", code)
	}
	for _, a := range []artifactAction{{Action: "approve", Version: 1}, {Action: "share", Version: 1, Account: "user:reviewer"}} {
		if e := s.changeArtifact(httptest.NewRequest("POST", "/", nil), "user:james", id, a); e != nil {
			t.Fatal(e)
		}
	}
	if status, got := get("user:reviewer", "shared/"+id+"/1/csv"); status != 200 || got != want {
		t.Fatalf("shared file unavailable: %d %q", status, got)
	}
	if e := s.changeArtifact(httptest.NewRequest("POST", "/", nil), "user:james", id, artifactAction{Action: "revoke", Account: "user:reviewer"}); e != nil {
		t.Fatal(e)
	}
	if code, _ := get("user:reviewer", "shared/"+id+"/1/csv"); code != 404 {
		t.Fatalf("revoked file readable: %d", code)
	}
}

func TestMonitorOncePerObservationAndQuietHours(t *testing.T) {
	s, e := Open(t.TempDir(), SampleOptions())
	if e != nil {
		t.Fatal(e)
	}
	owner := "user:james"
	if e = s.edit(owner, func(w *workspace) error {
		w.Monitors["test"] = &monitorRecord{ID: "test", Name: "Watch", Bot: "fern", Team: "hollow", URL: "sample://status", Field: "status", Match: "failure", FixURL: "sample://reset", FixBody: "{}", Interval: 1}
		w.Prefs = Preferences{Timezone: "UTC", QuietStart: "22:00", QuietEnd: "07:00"}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	check := func() {
		t.Helper()
		if e := s.check(context.Background(), owner, "test", true); e != nil {
			t.Fatal(e)
		}
	}
	check()
	if len(s.snapshot(owner).Deliveries) != 0 {
		t.Fatal("healthy sample generated noise")
	}
	if e = s.edit(owner, func(w *workspace) error { w.Sample = "failure"; return nil }); e != nil {
		t.Fatal(e)
	}
	check()
	check()
	got := s.snapshot(owner)
	if len(got.Deliveries) != 1 || !strings.Contains(got.Deliveries[0].Text, "Fix verified") {
		t.Fatalf("unexpected receipts: %+v", got.Deliveries)
	}
	if !s.Quiet(owner, time.Date(2026, 12, 1, 0, 5, 0, 0, time.UTC)) || s.Quiet(owner, time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)) {
		t.Fatal("overnight quiet window is wrong")
	}
}
