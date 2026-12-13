package main

import (
	"testing"

	"github.com/jmylchreest/lobslaw/internal/commandrisk"
	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestGitHubToolClassification(t *testing.T) {
	reads := 0
	for _, td := range tools.GitHubToolDefs() {
		if compute.GitHubWriteTool(td.Name) {
			if td.Effects == nil || td.Effects.State != types.ToolWrites || policyClassify([]string{"--tool", td.Name, "--json"}) != nil {
				t.Fatalf("write tool %s not classified as a write", td.Name)
			}
			continue
		}
		reads++
		if td.Effects == nil || td.Effects.State != types.ToolReads || !td.Effects.Network {
			t.Fatalf("not read-only: %+v", td)
		}
		labels := compute.ToolEffectLabels(*td.Effects)
		if len(labels) != 2 || !commandrisk.HasLabel(labels, commandrisk.LabelReads) || !commandrisk.HasLabel(labels, commandrisk.LabelNetwork) {
			t.Fatalf("wrong labels: %v", labels)
		}
		if err := policyClassify([]string{"--tool", td.Name, "--json"}); err != nil {
			t.Fatal(err)
		}
	}
	if reads == 0 {
		t.Fatal("no GitHub read tools")
	}
	if err := policyClassify([]string{"--tool", "github_file", "rm -rf /"}); err == nil {
		t.Fatal("mixed invocation accepted")
	}
}
