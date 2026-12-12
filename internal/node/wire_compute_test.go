package node

import "testing"

func TestToolVersionPreviewCountsRunes(t *testing.T) {
	if got := truncateLine("a界🦞more\nnext", 3); got != "a界🦞…" {
		t.Fatalf("preview: %q", got)
	}
	if got := truncateLine("a界🦞\nnext", 3); got != "a界🦞" {
		t.Fatalf("exact fit: %q", got)
	}
}
