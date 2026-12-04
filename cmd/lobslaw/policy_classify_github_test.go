package main

import (
	"testing"

	"github.com/jmylchreest/lobslaw/internal/commandrisk"
	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestGitHubToolClassification(t *testing.T) {
	if len(tools.GitHubToolDefs()) != 5 {
		t.Fatal("expected five GitHub read tools")
	}
	for _, td := range tools.GitHubToolDefs() {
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
	if err := policyClassify([]string{"--tool", "github_comment"}); err == nil {
		t.Fatal("write tool classified")
	}
	if err := policyClassify([]string{"--tool", "github_file", "rm -rf /"}); err == nil {
		t.Fatal("mixed invocation accepted")
	}
}
