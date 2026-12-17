package binaries

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

func TestInstallPolicyWritablePaths(t *testing.T) {
	const prefix = "/srv/lobslaw/usr/local"
	p := installPolicy(prefix)

	var writable []string
	for _, m := range p.Mounts {
		if m.Path == "/etc" {
			t.Error("policy grants all of /etc")
		}
		if m.Write {
			writable = append(writable, m.Path)
		}
		for _, banned := range []string{"/var", "/home", "/root", "/proc", "/sys", "/run", "/lobslaw"} {
			if m.Path == banned || strings.HasPrefix(m.Path, banned+"/") {
				t.Errorf("policy lists %s", m.Path)
			}
		}
	}
	slices.Sort(writable)
	want := []string{"/dev/full", "/dev/null", "/dev/shm", prefix, "/tmp"}
	slices.Sort(want)
	if !slices.Equal(writable, want) {
		t.Fatalf("writable = %v, want %v", writable, want)
	}
	if !p.NoNewPrivs {
		t.Error("NoNewPrivs not set")
	}
	for _, mech := range []string{sandbox.MechLandlock, sandbox.MechNoNewPrivs} {
		if !slices.Contains(p.Require, mech) {
			t.Errorf("%s not required", mech)
		}
	}
	for _, m := range p.Mounts {
		if m.Exec && m.Write && m.Path != prefix {
			t.Errorf("%s is writable and executable", m.Path)
		}
	}
}

func TestSandboxRunnerRefusesWithoutPrefix(t *testing.T) {
	_, err := sandboxRunner{}.Run(context.Background(), "true", nil, installEnv("", nil))
	if !errors.Is(err, errNoInstallPrefix) {
		t.Fatalf("err = %v, want errNoInstallPrefix", err)
	}
}

func TestSandboxRunnerRefusesNilEnv(t *testing.T) {
	_, err := sandboxRunner{prefix: t.TempDir()}.Run(context.Background(), "true", nil, nil)
	if !errors.Is(err, errNilEnv) {
		t.Fatalf("err = %v, want errNilEnv", err)
	}
}

func TestNonLinuxInstallIsRefused(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("refusal is the non-Linux behaviour")
	}
	prefix := t.TempDir()
	s := New(Config{InstallPrefix: prefix, Logger: quietLogger()})
	mgr := s.managers["npm"]
	err := mgr.Install(context.Background(), InstallSpec{Manager: "npm", Package: "p"}, s.runner, quietLogger())
	if !errors.Is(err, errSandboxUnavailable) {
		t.Fatalf("err = %v, want errSandboxUnavailable", err)
	}
}

func TestDefaultRunnerIsSandboxed(t *testing.T) {
	prefix := t.TempDir()
	s := New(Config{InstallPrefix: prefix, Logger: quietLogger()})
	r, ok := s.runner.(sandboxRunner)
	if !ok || r.prefix != prefix {
		t.Fatalf("default runner = %#v", s.runner)
	}
}

func TestBootstrapRefusedBeforeDownloadWhenUnsandboxable(t *testing.T) {
	for name, prefix := range map[string]string{"no prefix": ""} {
		t.Run(name, func(t *testing.T) {
			srv := scriptServer(t, "#!/bin/sh\n")
			pinBootstrap(t, "uvx", bootstrapRecipe{URL: srv.URL, Version: "1", ChecksumPrefix: sha256Prefixed("#!/bin/sh\n")})
			s := New(Config{HTTPClient: srv.Client(), Logger: quietLogger(), InstallPrefix: prefix})
			err := runBootstrap(context.Background(), s, "uvx", srv.Client())
			if !errors.Is(err, errNoInstallPrefix) {
				t.Fatalf("err = %v, want errNoInstallPrefix", err)
			}
		})
	}
}

type splitRunner struct {
	sandboxed, privileged *envRecorder
}

func (s splitRunner) Run(ctx context.Context, name string, args, env []string) (string, error) {
	return s.sandboxed.Run(ctx, name, args, env)
}

func (s splitRunner) Privileged() ProcessRunner { return s.privileged }

func TestSudoInstallsBypassSandboxWithAllowlistedEnv(t *testing.T) {
	setSecrets(t)
	body := "#!/bin/sh\nexit 0\n"
	srv := scriptServer(t, body)

	for _, name := range []string{"apt", "dnf", "pacman", "apk"} {
		t.Run(name, func(t *testing.T) {
			r := splitRunner{&envRecorder{}, &envRecorder{}}
			mgr := managersWithPrefix(nil, t.TempDir())[name]
			if err := mgr.Install(context.Background(), InstallSpec{Manager: name, Package: "p", Sudo: true}, r, quietLogger()); err != nil {
				t.Fatal(err)
			}
			assertSplit(t, r)
		})
	}
	t.Run("curl-sh sudo", func(t *testing.T) {
		r := splitRunner{&envRecorder{}, &envRecorder{}}
		mgr := newCurlShManagerWithPrefix(srv.Client(), t.TempDir())
		spec := InstallSpec{Manager: "curl-sh", URL: srv.URL, Checksum: sha256Prefixed(body), Sudo: true}
		if err := mgr.Install(context.Background(), spec, r, quietLogger()); err != nil {
			t.Fatal(err)
		}
		assertSplit(t, r)
	})
}

func assertSplit(t *testing.T, r splitRunner) {
	t.Helper()
	if n := len(r.sandboxed.calls); n != 0 {
		t.Errorf("%d sudo commands ran on the sandboxed runner", n)
	}
	if len(r.privileged.calls) < 2 {
		t.Fatalf("privileged calls = %d, want probe and install", len(r.privileged.calls))
	}
	for _, c := range r.privileged.calls {
		assertCleanEnv(t, c.name, c.env)
	}
}

func TestUserModeInstallsStayOnSandboxedRunner(t *testing.T) {
	r := splitRunner{&envRecorder{}, &envRecorder{}}
	mgr := managersWithPrefix(nil, t.TempDir())["pipx"]
	if err := mgr.Install(context.Background(), InstallSpec{Manager: "pipx", Package: "p"}, r, quietLogger()); err != nil {
		t.Fatal(err)
	}
	if len(r.sandboxed.calls) != 1 || len(r.privileged.calls) != 0 {
		t.Fatalf("sandboxed=%d privileged=%d", len(r.sandboxed.calls), len(r.privileged.calls))
	}
}

func TestInstallPolicyEtcEntriesAreSpecific(t *testing.T) {
	for _, m := range installPolicy("/p").Mounts {
		if strings.HasPrefix(m.Path, "/etc/") && (strings.Contains(m.Path, "lobslaw") || m.Write || m.Exec) {
			t.Errorf("bad /etc mount %+v", m)
		}
	}
}

func TestCaptureHelpUsesAllowlistedEnv(t *testing.T) {
	setSecrets(t)
	rec := &envRecorder{out: func(string, []string) string { return " usage: x \n" }}
	s := New(Config{InstallPrefix: t.TempDir(), Runner: rec, Logger: quietLogger()})
	if got := s.CaptureHelp(context.Background(), "x", ""); got != "usage: x" {
		t.Fatalf("help = %q", got)
	}
	if len(rec.calls) != 1 || rec.calls[0].name != "x" || !slices.Equal(rec.calls[0].args, []string{"--help"}) {
		t.Fatalf("calls = %+v", rec.calls)
	}
	assertCleanEnv(t, "help", rec.calls[0].env)
}

func TestCaptureHelpSkippedWhenSandboxRefuses(t *testing.T) {
	s := New(Config{Logger: quietLogger()})
	for range 2 {
		if got := s.CaptureHelp(context.Background(), "echo", "echo hi"); got != "" {
			t.Fatalf("help ran unconfined: %q", got)
		}
	}
}
