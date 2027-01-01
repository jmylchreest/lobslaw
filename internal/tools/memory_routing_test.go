package tools

import (
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestMemoryAndSoulDescriptionsInLLMTools(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	for _, defs := range [][]*types.ToolDef{MemoryToolDefs(), SoulToolDefs()} {
		for _, def := range defs {
			if err := r.Register(def); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"memory_write", []string{"asks you to remember", "facts people share", "soul_fragment_add"}},
		{"soul_fragment_add", []string{"Only", "owner explicitly asks", "personality or style", "memory_write", "facts people share"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, tool := range r.LLMTools() {
				if tool.Name != tc.name {
					continue
				}
				for _, want := range tc.want {
					if !strings.Contains(tool.Description, want) {
						t.Errorf("description missing %q: %s", want, tool.Description)
					}
				}
				return
			}
			t.Fatal("tool missing from model's list")
		})
	}
}
