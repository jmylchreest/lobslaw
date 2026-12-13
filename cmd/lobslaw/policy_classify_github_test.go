package main

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/commandrisk"
	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type classification struct {
	Tool                      string                  `json:"tool"`
	Labels                    []commandrisk.RiskLabel `json:"labels"`
	Effects                   types.ToolEffects       `json:"effects"`
	RequiresExactConfirmation bool                    `json:"requires_exact_confirmation"`
}

// classifyJSON decodes what the CLI prints, so the test checks the emitted verdict.
func classifyJSON(t *testing.T, tool string) classification {
	t.Helper()
	var buf bytes.Buffer
	if err := policyClassifyTo(&buf, []string{"--tool", tool, "--json"}); err != nil {
		t.Fatalf("classify %s: %v", tool, err)
	}
	var out classification
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil || out.Tool != tool {
		t.Fatalf("classify %s printed %q: %v", tool, buf.Bytes(), err)
	}
	return out
}

func TestGitHubToolClassification(t *testing.T) {
	reads := 0
	for _, td := range tools.GitHubToolDefs() {
		got := classifyJSON(t, td.Name)
		if compute.GitHubWriteTool(td.Name) {
			if got.Effects.State != types.ToolWrites || !got.RequiresExactConfirmation || !slices.Contains(got.Labels, commandrisk.LabelWrites) {
				t.Fatalf("write tool %s not classified as a confirmed write: %+v", td.Name, got)
			}
			continue
		}
		reads++
		if got.Effects.State != types.ToolReads || !got.Effects.Network || got.RequiresExactConfirmation {
			t.Fatalf("read tool %s not classified as a network read: %+v", td.Name, got)
		}
		if len(got.Labels) != 2 || !commandrisk.HasLabel(got.Labels, commandrisk.LabelReads) || !commandrisk.HasLabel(got.Labels, commandrisk.LabelNetwork) {
			t.Fatalf("wrong labels for %s: %v", td.Name, got.Labels)
		}
	}
	if reads == 0 {
		t.Fatal("no GitHub read tools")
	}
	if err := policyClassifyTo(io.Discard, []string{"--tool", "github_file", "rm -rf /"}); err == nil {
		t.Fatal("mixed invocation accepted")
	}
}
