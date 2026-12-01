package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadFileHappyPath(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "x.txt")
	_ = os.WriteFile(path, []byte("one\ntwo\nthree\nfour\n"), 0o644)

	out, exit, err := readFileBuiltin(context.Background(), map[string]string{"path": path})
	if err != nil || exit != 0 {
		t.Fatalf("err=%v exit=%d", err, exit)
	}
	var payload struct {
		LineCount int    `json:"line_count"`
		Content   string `json:"content"`
	}
	_ = json.Unmarshal(out, &payload)
	if payload.LineCount != 4 {
		t.Errorf("line_count = %d; want 4", payload.LineCount)
	}
	if !strings.Contains(payload.Content, "three") {
		t.Errorf("content missing 'three': %q", payload.Content)
	}
}

func TestReadFileOffsetLimit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "x.txt")
	_ = os.WriteFile(path, []byte("a\nb\nc\nd\ne\n"), 0o644)

	out, _, _ := readFileBuiltin(context.Background(), map[string]string{
		"path":   path,
		"offset": "2",
		"limit":  "2",
	})
	var payload struct {
		Content  string `json:"content"`
		Returned int    `json:"returned"`
	}
	_ = json.Unmarshal(out, &payload)
	if payload.Returned != 2 {
		t.Errorf("returned = %d; want 2", payload.Returned)
	}
	if payload.Content != "c\nd" {
		t.Errorf("content = %q; want \"c\\nd\"", payload.Content)
	}
}

func TestReadFileRejectsRelativePath(t *testing.T) {
	t.Parallel()
	_, exit, _ := readFileBuiltin(context.Background(), map[string]string{"path": "relative.txt"})
	if exit == 0 {
		t.Error("relative path should produce a tool error (exit != 0)")
	}
}

func TestReadFileRejectsMissing(t *testing.T) {
	t.Parallel()
	_, exit, _ := readFileBuiltin(context.Background(), map[string]string{"path": "/does/not/exist"})
	if exit == 0 {
		t.Error("missing file should produce a tool error (exit != 0)")
	}
}

func TestSearchFilesMatchesAndEmpty(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello world\nlobslaw\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "b.txt"), []byte("unrelated\n"), 0o644)

	out, exit, err := searchFilesBuiltin(context.Background(), map[string]string{
		"pattern": "lobslaw",
		"path":    dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if exit != 0 {
		t.Errorf("exit = %d", exit)
	}
	var payload struct {
		Matches []map[string]any `json:"matches"`
	}
	_ = json.Unmarshal(out, &payload)
	if len(payload.Matches) != 1 {
		t.Errorf("matches = %d; want 1: %+v", len(payload.Matches), payload.Matches)
	}

	// No-match → empty matches + exit 0.
	out, exit, err = searchFilesBuiltin(context.Background(), map[string]string{
		"pattern": "zznomatchzz",
		"path":    dir,
	})
	if err != nil || exit != 0 {
		t.Fatalf("no-match err=%v exit=%d", err, exit)
	}
	_ = json.Unmarshal(out, &payload)
	if len(payload.Matches) != 0 {
		t.Errorf("no-match should be empty; got %d", len(payload.Matches))
	}
}

func TestSearchFilesRejectsEmptyPattern(t *testing.T) {
	t.Parallel()
	_, exit, _ := searchFilesBuiltin(context.Background(), map[string]string{})
	if exit == 0 {
		t.Error("empty pattern should produce a tool error (exit != 0)")
	}
}

func TestSearchFilesExcludesProtectedPaths(t *testing.T) {
	rg, rgErr := exec.LookPath("rg")
	for _, backend := range []string{"rg", "grep"} {
		t.Run(backend, func(t *testing.T) {
			binDir := t.TempDir()
			if backend == "rg" {
				if rgErr != nil {
					t.Skip("ripgrep is not installed")
				}
				if err := os.Symlink(rg, filepath.Join(binDir, "rg")); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", binDir)
			root := t.TempDir()
			withMounts(t, map[string]string{"workspace": root})
			for _, name := range []string{
				"notes.txt", "nested/notes.txt", "secret.key", "nested/secret.pem",
				"secret.jwt", ".git-credentials", ".env", "nested/.env.local", ".envrc",
				"state.db", ".ssh/id_rsa", ".aws/credentials", ".kube/config", ".gnupg/private",
			} {
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("needle\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, glob := range []string{"", "*", "*.key", "*.pem", ".env*"} {
				t.Run("glob="+glob, func(t *testing.T) {
					out, exit, err := searchFilesBuiltin(t.Context(), map[string]string{
						"path": "workspace", "pattern": "needle", "glob": glob,
					})
					if err != nil || exit != 0 {
						t.Fatalf("err=%v exit=%d output=%s", err, exit, out)
					}
					var payload struct {
						Matches []struct {
							Path string `json:"path"`
							Line string `json:"line"`
						} `json:"matches"`
					}
					if err := json.Unmarshal(out, &payload); err != nil {
						t.Fatal(err)
					}
					want := 0
					if glob == "" || glob == "*" {
						want = 2
					}
					bin, argv := chooseSearchCommand("needle", root, glob)
					raw, err := exec.CommandContext(t.Context(), bin, argv...).Output()
					if err != nil {
						if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
							t.Fatal(err)
						}
					}
					if lines := strings.Count(string(raw), "\n"); lines != want {
						t.Errorf("unfiltered search returned %d lines; want %d: %s", lines, want, raw)
					}
					for line := range strings.SplitSeq(string(raw), "\n") {
						ordinaryMatch := line == filepath.Join(root, "notes.txt")+":1:needle" ||
							line == filepath.Join(root, "nested", "notes.txt")+":1:needle"
						if line != "" && !ordinaryMatch {
							t.Errorf("search read a protected file: %s", line)
						}
					}
					if len(payload.Matches) != want {
						t.Fatalf("matches=%+v; want %d ordinary matches", payload.Matches, want)
					}
					for _, match := range payload.Matches {
						if filepath.Base(match.Path) != "notes.txt" || match.Line != "needle" {
							t.Errorf("unexpected match: %+v", match)
						}
					}
				})
			}
		})
	}
}

func TestParseSearchOutputFiltersProtectedPaths(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	key := filepath.Join(root, "secret.key")
	if err := os.WriteFile(key, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "ordinary.txt")
	if err := os.Symlink(key, alias); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(root, "notes.txt")
	raw := key + ":1:secret\n" + alias + ":1:secret\n" +
		filepath.Join(root, ".ssh", "id_rsa") + ":1:secret\n" + notes + ":2:ordinary\n"
	matches := parseSearchOutput("rg", []byte(raw))
	if len(matches) != 1 {
		t.Fatalf("matches=%+v; want one ordinary match", matches)
	}
	if matches[0]["path"] != notes || matches[0]["line_number"] != 2 || matches[0]["line"] != "ordinary" {
		t.Errorf("unexpected ordinary match: %+v", matches[0])
	}
}
