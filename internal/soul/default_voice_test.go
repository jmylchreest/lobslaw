package soul

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const legacyInitSoul = `---
name: assistant
scope: default
emotive_style:
  emoji_usage: minimal
  excitement: 5
  formality: 5
  directness: 6
  sarcasm: 2
  humor: 3
---

You are assistant. Answer clearly and truthfully. Refuse destructive
actions that aren't explicitly authorized. Prefer short, direct
replies over preamble.
`

func TestLoadRefreshesOnlyStockVoice(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, raw string
		stock     bool
	}{
		{"stock", legacyInitSoul, true},
		{"CRLF", strings.ReplaceAll(legacyInitSoul, "\n", "\r\n"), true},
		{"stock with comment", strings.Replace(legacyInitSoul, "scope: default", "scope: default # my copy", 1), false},
		{"renamed", strings.ReplaceAll(legacyInitSoul, "assistant", "Fable"), false},
		{"edited body", legacyInitSoul + "\nExplain tradeoffs.", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := []byte(tc.raw)
			path := filepath.Join(t.TempDir(), "SOUL.md")
			if err := os.WriteFile(path, raw, 0o444); err != nil {
				t.Fatal(err)
			}
			got, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			original, err := Parse(raw, path)
			if err != nil {
				t.Fatal(err)
			}
			wantBody := original.Body
			if tc.stock {
				wantBody = DefaultSoul().Body
			}
			if got.Body != wantBody || got.Config.Name != original.Config.Name || got.Config.EmotiveStyle != original.Config.EmotiveStyle {
				t.Fatalf("voice = %q, config = %+v; stock = %t", got.Body, got.Config, tc.stock)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, raw) {
				t.Fatalf("load changed the file: %v", err)
			}
		})
	}
}

func TestContainerSoulsMatchDefaultVoice(t *testing.T) {
	t.Parallel()
	for _, deploy := range []string{"docker", "podman"} {
		t.Run(deploy, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join("..", "..", "deploy", deploy, "SOUL.md")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			got, err := Parse(raw, path)
			if err != nil {
				t.Fatal(err)
			}
			if got.Body != DefaultSoul().Body {
				t.Fatalf("%s template has a different default voice", deploy)
			}
		})
	}
}
