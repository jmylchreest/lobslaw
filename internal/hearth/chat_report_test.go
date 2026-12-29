package hearth

import (
	"errors"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestChatReportRefusesLocalOnlyVersions(t *testing.T) {
	s := chatJobService(t, Options{})
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Artifacts["report"] = &Artifact{Bot: "fern", Title: "Local-only report", Versions: []Version{{Number: 1, Text: "Secret findings", LocalOnly: true}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ref := types.ReportReference{ID: "report", Version: 1}
	if _, err := s.ChatReport(testOwner, "fern", ref); !errors.Is(err, ErrLocalOnlyChat) {
		t.Fatalf("local-only version did not refuse chat report: %v", err)
	}
}

func TestChatReportRefusesLocalOnlyProducingJob(t *testing.T) {
	s := chatJobService(t, Options{})
	addTestJob(t, s, testOwner, Job{ID: "job-local", Title: "Local scan", Outcome: "Compare", Bot: "fern", State: "working", LocalOnly: true})
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Artifacts["report"] = &Artifact{Bot: "fern", Title: "Report", Versions: []Version{{Number: 1, Text: "Private findings", Job: "job-local"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ref := types.ReportReference{ID: "report", Version: 1}
	if _, err := s.ChatReport(testOwner, "fern", ref); !errors.Is(err, ErrLocalOnlyChat) {
		t.Fatalf("version from local-only job did not refuse chat report: %v", err)
	}
}

func TestChatReportServesNonLocalOnlyVersion(t *testing.T) {
	s := chatJobService(t, Options{})
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Artifacts["report"] = &Artifact{Bot: "fern", Title: "Public report", Versions: []Version{{Number: 1, Text: "Shared findings"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ref := types.ReportReference{ID: "report", Version: 1}
	got, err := s.ChatReport(testOwner, "fern", ref)
	if err != nil || !strings.Contains(got, "Shared findings") {
		t.Fatalf("plain version refused or wrong text: %q, %v", got, err)
	}
}
