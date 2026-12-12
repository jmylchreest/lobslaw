package main

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/soul"
)

func TestInitVoicePresetPrompt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ input, want string }{
		{"\n", "direct"},
		{"warm\n", "warm"},
		{"dry-wit\n", "dry-wit"},
		{"surprise\n", ""},
	} {
		t.Run(tc.input, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			got, err := promptSoulPreset(bufio.NewReader(strings.NewReader(tc.input)), &out)
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("preset = %q, err = %v; want %q", got, err, tc.want)
			}
			for _, text := range []string{"Did the upload work?", "Direct", "Warm", "Dry wit", "stayed put"} {
				if !strings.Contains(out.String(), text) {
					t.Errorf("picker missing %q", text)
				}
			}
		})
	}
}

func TestInitWritesVoicePresetFromEnv(t *testing.T) {
	t.Setenv("LOBSLAW_INIT_PROVIDER_ENDPOINT", "https://example.test/v1")
	t.Setenv("LOBSLAW_INIT_PROVIDER_MODEL", "test")
	t.Setenv("LOBSLAW_INIT_PROVIDER_API_KEY", "test")
	t.Setenv("LOBSLAW_INIT_SOUL_NAME", "Ada: Example")
	for _, tc := range []struct{ id, guidance string }{
		{"", "Put the answer first"},
		{"direct", "Put the answer first"},
		{"warm", "Acknowledge setbacks"},
		{"dry-wit", "understated joke"},
		{"unknown", ""},
	} {
		t.Run(tc.id, func(t *testing.T) {
			t.Setenv("LOBSLAW_INIT_SOUL_PRESET", tc.id)
			ans := initAnswers{Dir: filepath.Join(t.TempDir(), "fresh")}
			if err := fillFromEnv(&ans); err != nil {
				t.Fatal(err)
			}
			err := runInit(ans)
			if tc.guidance == "" {
				if err == nil || !strings.Contains(err.Error(), "unknown") {
					t.Fatalf("unknown preset error = %v", err)
				}
				if _, err := os.Stat(ans.Dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("invalid init created files: stat error = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := soul.Load(filepath.Join(ans.Dir, "SOUL.md"))
			if err != nil {
				t.Fatal(err)
			}
			if got.Config.Name != "Ada: Example" || !strings.Contains(got.Body, tc.guidance) {
				t.Fatalf("soul name = %q, body = %q", got.Config.Name, got.Body)
			}
			if tc.id == "" && got.Body != soul.DefaultSoul().Body {
				t.Fatal("fresh default and runtime fallback must use the same voice")
			}
		})
	}
}
