package node

import (
	"io"
	"log/slog"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/skills"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestToolCatalogueListsProseSkills(t *testing.T) {
	t.Parallel()
	reg := tools.NewRegistry()
	if err := reg.Register(&types.ToolDef{Name: "notify", Description: "send", Path: "builtin:notify", RiskTier: types.RiskCommunicating}); err != nil {
		t.Fatal(err)
	}
	installed := skills.NewRegistry(slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, s := range []*skills.Skill{
		{Manifest: skills.Manifest{Name: "tidy-notes", Description: "How to tidy notes", Runtime: skills.RuntimeProse}, Tier: skills.TierOperator},
		{Manifest: skills.Manifest{Name: "runner", Runtime: skills.RuntimePython}, Tier: skills.TierOperator},
		{Manifest: skills.Manifest{Name: "private-guide", Runtime: skills.RuntimeProse}, Tier: skills.TierAgent},
		{Manifest: skills.Manifest{Name: "notify", Runtime: skills.RuntimeProse}, Tier: skills.TierOperator},
	} {
		installed.Put(s)
	}
	got := toolCatalogueAdapter{reg: reg, skills: installed}.List()
	want := []console.ToolInfo{
		{Name: "notify", Description: "send"},
		{Name: "tidy-notes", Description: "How to tidy notes", Kind: console.ToolKindProseSkill},
	}
	if len(got) != len(want) {
		t.Fatalf("catalogue = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if without := (toolCatalogueAdapter{reg: reg}).List(); len(without) != 1 || without[0].Kind != "" {
		t.Fatalf("no skill registry changed the tools: %+v", without)
	}
}
