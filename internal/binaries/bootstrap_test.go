package binaries

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testCommit = "0123456789abcdef0123456789abcdef01234567"

func pinBootstrap(t *testing.T, name string, r bootstrapRecipe) {
	t.Helper()
	old := knownBootstraps[name]
	knownBootstraps[name] = r
	t.Cleanup(func() { knownBootstraps[name] = old })
}

func scriptServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	t.Cleanup(srv.Close)
	return srv
}

func TestShippedBootstrapsArePinned(t *testing.T) {
	if err := knownBootstraps["uvx"].scriptPin("uvx"); err != nil {
		t.Errorf("uvx: %v", err)
	}
	if err := knownBootstraps["brew"].gitPin("brew"); err != nil {
		t.Errorf("brew: %v", err)
	}
	if u := knownBootstraps["uvx"].URL; !strings.Contains(u, "/"+uvVersion+"/") {
		t.Errorf("uv installer URL %q is not versioned", u)
	}
}

func TestRunBootstrapRefusesUnpinned(t *testing.T) {
	srv := scriptServer(t, "#!/bin/sh\n")
	cases := map[string]bootstrapRecipe{
		"no version":   {URL: srv.URL, ChecksumPrefix: sha256Prefixed("#!/bin/sh\n")},
		"no checksum":  {URL: srv.URL, Version: "1"},
		"bad checksum": {URL: srv.URL, Version: "1", ChecksumPrefix: "sha256:abc"},
		"bare hex":     {URL: srv.URL, Version: "1", ChecksumPrefix: strings.Repeat("a", 64)},
	}
	for name, recipe := range cases {
		t.Run(name, func(t *testing.T) {
			pinBootstrap(t, "uvx", recipe)
			rec := &envRecorder{}
			s := New(Config{HTTPClient: srv.Client(), Runner: rec, Logger: quietLogger(), InstallPrefix: t.TempDir()})
			err := runBootstrap(context.Background(), s, "uvx", srv.Client())
			if !errors.Is(err, errUnpinned) {
				t.Fatalf("err = %v, want errUnpinned", err)
			}
			if len(rec.calls) != 0 {
				t.Fatalf("unpinned recipe ran %d commands", len(rec.calls))
			}
		})
	}
}

func TestRunBootstrapRefusesChecksumMismatch(t *testing.T) {
	srv := scriptServer(t, "#!/bin/sh\necho tampered\n")
	pinBootstrap(t, "uvx", bootstrapRecipe{URL: srv.URL, Version: "1", ChecksumPrefix: sha256Prefixed("#!/bin/sh\n")})
	rec := &envRecorder{}
	s := New(Config{HTTPClient: srv.Client(), Runner: rec, Logger: quietLogger(), InstallPrefix: t.TempDir()})
	err := runBootstrap(context.Background(), s, "uvx", srv.Client())
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v, want checksum mismatch", err)
	}
	if len(rec.calls) != 0 {
		t.Fatalf("mismatched script was executed: %v", rec.calls)
	}
}

func TestUvBootstrapInstallsIntoPrefix(t *testing.T) {
	body := "#!/bin/sh\nexit 0\n"
	srv := scriptServer(t, body)
	pinBootstrap(t, "uvx", bootstrapRecipe{
		URL: srv.URL, Version: "1", ChecksumPrefix: sha256Prefixed(body),
		Env: map[string]string{"UV_NO_MODIFY_PATH": "1"},
	})
	prefix := t.TempDir()
	rec := &envRecorder{}
	s := New(Config{HTTPClient: srv.Client(), Runner: rec, Logger: quietLogger(), InstallPrefix: prefix})
	_ = runBootstrap(context.Background(), s, "uvx", srv.Client())
	if len(rec.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(rec.calls))
	}
	env := rec.calls[0].env
	if v, _ := envValue(env, "UV_INSTALL_DIR"); v != prefix+"/bin" {
		t.Errorf("UV_INSTALL_DIR = %q", v)
	}
	if v, _ := envValue(env, "UV_NO_MODIFY_PATH"); v != "1" {
		t.Errorf("UV_NO_MODIFY_PATH = %q", v)
	}
}

func brewTestSatisfier(t *testing.T, rec *envRecorder) (*Satisfier, string) {
	t.Helper()
	prefix := t.TempDir()
	return New(Config{Runner: rec, Logger: quietLogger(), InstallPrefix: prefix}), prefix
}

func brewHeadReports(commit string) func(string, []string) string {
	return func(_ string, args []string) string {
		if len(args) > 3 && args[2] == "rev-parse" {
			return commit + "\n"
		}
		return ""
	}
}

func TestBrewBootstrapFetchesPinnedCommit(t *testing.T) {
	pinBootstrap(t, "brew", bootstrapRecipe{URL: "https://example.test/brew", Version: "9.9.9", Commit: testCommit})
	rec := &envRecorder{out: brewHeadReports(testCommit)}
	s, prefix := brewTestSatisfier(t, rec)

	_ = s.managers["brew"].(Bootstrappable).Bootstrap(context.Background(), s)

	var joined []string
	for _, c := range rec.calls {
		if c.name != "git" {
			t.Fatalf("unexpected command %q", c.name)
		}
		joined = append(joined, strings.Join(c.args, " "))
	}
	repo := prefix + "/Homebrew"
	want := []string{
		"init --quiet " + repo,
		"-C " + repo + " remote add origin https://example.test/brew",
		"-C " + repo + " fetch --quiet --depth=1 origin " + testCommit,
		"-C " + repo + " -c advice.detachedHead=false checkout --quiet FETCH_HEAD",
		"-C " + repo + " rev-parse HEAD",
	}
	if strings.Join(joined, "\n") != strings.Join(want, "\n") {
		t.Fatalf("git calls:\n%s\nwant:\n%s", strings.Join(joined, "\n"), strings.Join(want, "\n"))
	}
	if _, err := os.Readlink(filepath.Join(prefix, "bin", "brew")); err != nil {
		t.Errorf("brew symlink not created: %v", err)
	}
}

func TestBrewBootstrapRefusesHeadMismatch(t *testing.T) {
	pinBootstrap(t, "brew", bootstrapRecipe{URL: "https://example.test/brew", Version: "9.9.9", Commit: testCommit})
	rec := &envRecorder{out: brewHeadReports(strings.Repeat("f", 40))}
	s, prefix := brewTestSatisfier(t, rec)

	err := s.managers["brew"].(Bootstrappable).Bootstrap(context.Background(), s)
	if err == nil || !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("err = %v, want pinned-commit refusal", err)
	}
	if _, lerr := os.Lstat(filepath.Join(prefix, "bin", "brew")); lerr == nil {
		t.Error("brew was linked despite a commit mismatch")
	}
}

func TestBrewBootstrapRefusesExistingRepoAtOtherCommit(t *testing.T) {
	pinBootstrap(t, "brew", bootstrapRecipe{URL: "https://example.test/brew", Version: "9.9.9", Commit: testCommit})
	rec := &envRecorder{out: brewHeadReports(strings.Repeat("e", 40))}
	s, prefix := brewTestSatisfier(t, rec)
	if err := os.MkdirAll(prefix+"/Homebrew", 0o755); err != nil {
		t.Fatal(err)
	}

	err := s.managers["brew"].(Bootstrappable).Bootstrap(context.Background(), s)
	if err == nil || !strings.Contains(err.Error(), "remove it") {
		t.Fatalf("err = %v, want refusal", err)
	}
	if len(rec.calls) != 1 {
		t.Fatalf("calls = %d, want only the rev-parse", len(rec.calls))
	}
}

func TestBrewBootstrapRefusesUnpinned(t *testing.T) {
	pinBootstrap(t, "brew", bootstrapRecipe{URL: "https://example.test/brew", Version: "9.9.9"})
	rec := &envRecorder{}
	s, _ := brewTestSatisfier(t, rec)
	err := s.managers["brew"].(Bootstrappable).Bootstrap(context.Background(), s)
	if !errors.Is(err, errUnpinned) {
		t.Fatalf("err = %v, want errUnpinned", err)
	}
	if len(rec.calls) != 0 {
		t.Fatalf("unpinned brew ran %d commands", len(rec.calls))
	}
}
