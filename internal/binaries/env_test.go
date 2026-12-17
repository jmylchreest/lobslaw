package binaries

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type envCall struct {
	name string
	args []string
	env  []string
}

type envRecorder struct {
	calls []envCall
	out   func(name string, args []string) string
}

func (r *envRecorder) Run(_ context.Context, name string, args []string, env []string) (string, error) {
	r.calls = append(r.calls, envCall{name: name, args: append([]string(nil), args...), env: env})
	if r.out != nil {
		return r.out(name, args), nil
	}
	return "", nil
}

var secretNames = []string{"LOBSLAW_MEMORY_KEY", "ANTHROPIC_API_KEY", "TELEGRAM_BOT_TOKEN"}

func setSecrets(t *testing.T) {
	t.Helper()
	for _, n := range secretNames {
		t.Setenv(n, "dummy-"+n)
	}
}

func assertCleanEnv(t *testing.T, label string, env []string) {
	t.Helper()
	if env == nil {
		t.Errorf("%s: env is nil (would inherit the parent environment)", label)
		return
	}
	for _, kv := range env {
		for _, n := range secretNames {
			if strings.HasPrefix(kv, n+"=") || strings.Contains(kv, "dummy-"+n) {
				t.Errorf("%s: secret %s reached the subprocess", label, n)
			}
		}
	}
}

func envValue(env []string, key string) (string, bool) {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v, true
		}
	}
	return "", false
}

func TestInstallEnvAllowlist(t *testing.T) {
	setSecrets(t)
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("HTTPS_PROXY", "http://proxy.example:3128")
	t.Setenv("HOME", "/home/real")
	prefix := t.TempDir()

	env := installEnv(prefix, map[string]string{"X_EXTRA": "1"})
	assertCleanEnv(t, "installEnv", env)
	if v, _ := envValue(env, "PATH"); v != "/usr/bin:/bin" {
		t.Errorf("PATH = %q", v)
	}
	if v, _ := envValue(env, "HTTPS_PROXY"); v != "http://proxy.example:3128" {
		t.Errorf("HTTPS_PROXY = %q", v)
	}
	if v, _ := envValue(env, "HOME"); v != prefix+"/home" {
		t.Errorf("HOME = %q, want prefix/home", v)
	}
	if v, _ := envValue(env, "X_EXTRA"); v != "1" {
		t.Errorf("extra missing: %v", env)
	}
}

func TestInstallEnvNeverNil(t *testing.T) {
	if installEnv("", nil) == nil {
		t.Fatal("installEnv returned nil")
	}
}

func TestRunnerRefusesNilEnv(t *testing.T) {
	if _, err := (ShellRunner{}).Run(context.Background(), "true", nil, nil); err == nil {
		t.Fatal("ShellRunner accepted a nil env")
	}
	err := runManagerCmdEnv(context.Background(), &envRecorder{}, quietLogger(), "x", false, nil, nil)
	if err == nil {
		t.Fatal("runManagerCmdEnv accepted a nil env")
	}
}

func TestEveryManagerInstallGetsAllowlistedEnv(t *testing.T) {
	setSecrets(t)
	prefix := t.TempDir()
	mgrs := managersWithPrefix(http.DefaultClient, prefix)
	delete(mgrs, "gh-release")
	delete(mgrs, "curl-sh")

	for name, mgr := range mgrs {
		t.Run(name, func(t *testing.T) {
			rec := &envRecorder{}
			spec := InstallSpec{Manager: name, Package: "pkg", Sudo: !mgr.UserMode()}
			if err := mgr.Install(context.Background(), spec, rec, quietLogger()); err != nil {
				t.Fatalf("Install: %v", err)
			}
			if len(rec.calls) == 0 {
				t.Fatal("no process was run")
			}
			for _, c := range rec.calls {
				assertCleanEnv(t, c.name+" "+strings.Join(c.args, " "), c.env)
				if _, ok := envValue(c.env, "PATH"); !ok {
					t.Errorf("%s: PATH missing", c.name)
				}
			}
		})
	}
}

func TestPrefixManagersSetTheirPrefixVars(t *testing.T) {
	prefix := t.TempDir()
	want := map[string]string{
		"pipx":       "PIPX_HOME",
		"uvx":        "UV_TOOL_DIR",
		"npm":        "NPM_CONFIG_PREFIX",
		"cargo":      "CARGO_HOME",
		"go-install": "GOBIN",
		"brew":       "HOMEBREW_PREFIX",
	}
	mgrs := managersWithPrefix(nil, prefix)
	for name, key := range want {
		rec := &envRecorder{}
		if err := mgrs[name].Install(context.Background(), InstallSpec{Manager: name, Package: "p"}, rec, quietLogger()); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, ok := envValue(rec.calls[0].env, key); !ok {
			t.Errorf("%s: %s missing from env %v", name, key, rec.calls[0].env)
		}
	}
}

func TestCurlShInstallGetsAllowlistedEnv(t *testing.T) {
	setSecrets(t)
	body := "#!/bin/sh\nexit 0\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer srv.Close()

	prefix := t.TempDir()
	mgr := newCurlShManagerWithPrefix(srv.Client(), prefix)
	rec := &envRecorder{}
	spec := InstallSpec{Manager: "curl-sh", URL: srv.URL, Checksum: sha256Prefixed(body)}
	for _, sudo := range []bool{false, true} {
		spec.Sudo = sudo
		if err := mgr.Install(context.Background(), spec, rec, quietLogger()); err != nil {
			t.Fatalf("sudo=%v: %v", sudo, err)
		}
	}
	if len(rec.calls) < 3 {
		t.Fatalf("expected sh, sudo probe and sudo sh, got %d calls", len(rec.calls))
	}
	for _, c := range rec.calls {
		assertCleanEnv(t, c.name, c.env)
	}
}

func TestBootstrapsGetAllowlistedEnv(t *testing.T) {
	setSecrets(t)
	body := "#!/bin/sh\nexit 0\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer srv.Close()

	prefix := t.TempDir()
	rec := &envRecorder{}
	s := New(Config{HTTPClient: srv.Client(), Runner: rec, Logger: quietLogger(), InstallPrefix: prefix})

	pinBootstrap(t, "uvx", bootstrapRecipe{URL: srv.URL, Version: "1.2.3", ChecksumPrefix: sha256Prefixed(body)})

	_ = runBootstrap(context.Background(), s, "uvx", srv.Client())
	_ = s.managers["brew"].(Bootstrappable).Bootstrap(context.Background(), s)

	if len(rec.calls) < 2 {
		t.Fatalf("expected uv installer and git clone, got %d calls", len(rec.calls))
	}
	for _, c := range rec.calls {
		assertCleanEnv(t, c.name, c.env)
	}
}

func sha256Prefixed(body string) string {
	sum := sha256.Sum256([]byte(body))
	return "sha256:" + hex.EncodeToString(sum[:])
}
