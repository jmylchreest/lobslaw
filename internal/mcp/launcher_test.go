package mcp

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/tools"
)

func TestUnpinnedPackage(t *testing.T) {
	t.Parallel()
	uvInstall := []string{"uv", "tool", "install", "minimax-mcp==0.0.18"}
	npmInstall := []string{"npm", "install", "-g", "@scope/server@1.2.3"}
	cases := []struct {
		name    string
		command string
		args    []string
		install []string
		want    string // "" when nothing floats
	}{
		// npx
		{"npx bare", "npx", []string{"-y", "server-everything"}, nil, "server-everything"},
		{"npx latest", "/usr/bin/npx", []string{"server@latest"}, nil, "server@latest"},
		{"npx range", "npx", []string{"server@^1.2.3"}, nil, "server@^1.2.3"},
		{"npx partial version", "npx", []string{"server@1.2"}, nil, "server@1.2"},
		{"npx exact", "npx", []string{"server@1.2.3"}, nil, ""},
		{"npx prerelease and build", "npx", []string{"server@1.2.3-rc.1+abc"}, nil, ""},
		{"npx exact prerelease", "npx", []string{"server@1.2.3-beta.2"}, nil, ""},
		{"npx range after a prerelease", "npx", []string{"server@1.2.3-beta || 2.0.0"}, nil, "server@1.2.3-beta || 2.0.0"},
		{"npx leading zero prerelease", "npx", []string{"server@1.2.3-01"}, nil, "server@1.2.3-01"},
		{"npx empty build", "npx", []string{"server@1.2.3+"}, nil, "server@1.2.3+"},
		{"npx scoped exact", "npx", []string{"-y", "@scope/server@1.2.3"}, nil, ""},
		{"npx scoped bare", "npx", []string{"@scope/server"}, nil, "@scope/server"},
		{"npx scoped latest", "npx", []string{"@scope/server@latest"}, nil, "@scope/server@latest"},
		{"npx value flag before spec", "npx", []string{"--registry", "https://r.example", "server"}, nil, "server"},
		{"npx package flag", "npx", []string{"-p", "server", "server-bin"}, nil, "server"},
		{"npx package flag inline", "npx", []string{"--package=@scope/server@1.2.3", "bin@latest"}, nil, ""},
		{"npx double dash", "npx", []string{"--yes", "--", "server", "--package=other"}, nil, "server"},
		{"npx args after spec ignored", "npx", []string{"server@1.2.3", "-p", "other"}, nil, ""},
		{"npx git", "npx", []string{"github:user/repo"}, nil, ""},
		{"npx shorthand", "npx", []string{"user/repo"}, nil, ""},
		{"npx git url", "npx", []string{"git+https://example.com/x.git"}, nil, ""},
		{"npx tarball url", "npx", []string{"https://example.com/x.tgz"}, nil, ""},
		{"npx path", "npx", []string{"./local"}, nil, ""},
		{"npx alias", "npx", []string{"server@npm:other@1"}, nil, ""},
		// npm exec: -p is --parseable, not a package
		{"npm exec bare", "npm", []string{"exec", "--", "server"}, nil, "server"},
		{"npm x latest", "npm", []string{"x", "server@latest"}, nil, "server@latest"},
		{"npm exec package flag", "npm", []string{"exec", "--package", "server@2", "--", "bin"}, nil, "server@2"},
		{"npm exec exact", "npm", []string{"exec", "server@2.0.0"}, nil, ""},
		// bunx and bun x
		{"bunx bare", "bunx", []string{"--bun", "server"}, nil, "server"},
		{"bunx exact", "bunx", []string{"server@3.1.4"}, nil, ""},
		{"bunx cwd before spec", "bunx", []string{"--cwd", "/srv", "server@latest"}, nil, "server@latest"},
		{"bun x scoped", "bun", []string{"x", "@scope/server"}, nil, "@scope/server"},
		{"bun x package flag", "bun", []string{"x", "-p", "@scope/server@1.0.0", "bin"}, nil, ""},
		// pnpm dlx and its aliases
		{"pnpm dlx bare", "pnpm", []string{"dlx", "server"}, nil, "server"},
		{"pnpm dlx package flag", "pnpm", []string{"dlx", "--package=server@1", "bin"}, nil, "server@1"},
		{"pnpm dlx exact", "pnpm", []string{"dlx", "--silent", "server@1.0.0"}, nil, ""},
		{"pnpx latest", "pnpx", []string{"server@latest"}, nil, "server@latest"},
		{"pnx bare", "pnx", []string{"server"}, nil, "server"},
		{"pnpm exec is not a launcher", "pnpm", []string{"exec", "server"}, nil, ""},
		// uvx and uv tool run
		{"uvx bare", "uvx", []string{"minimax-mcp"}, nil, "minimax-mcp"},
		{"uvx latest", "uvx", []string{"minimax-mcp@latest"}, nil, "minimax-mcp@latest"},
		{"uvx at version", "uvx", []string{"minimax-mcp@0.0.18"}, nil, ""},
		{"uvx from exact", "uvx", []string{"--from", "minimax-mcp==0.0.18", "minimax"}, nil, ""},
		{"uvx from triple equals", "uvx", []string{"--from=minimax-mcp===0.0.18", "minimax"}, nil, ""},
		{"uvx from range", "uvx", []string{"--from", "minimax-mcp>=0.0.18", "minimax"}, nil, "minimax-mcp>=0.0.18"},
		{"uvx from wildcard", "uvx", []string{"--from", "minimax-mcp==0.*", "minimax"}, nil, "minimax-mcp==0.*"},
		{"uvx from bare", "uvx", []string{"--from", "minimax-mcp", "minimax"}, nil, "minimax-mcp"},
		{"uvx from extras exact", "uvx", []string{"--from", "mcp-server[cli]==1.0", "srv"}, nil, ""},
		{"uvx python flag before spec", "uvx", []string{"-p", "3.12", "--with", "x", "minimax-mcp"}, nil, "minimax-mcp"},
		{"uvx git", "uvx", []string{"--from", "git+https://github.com/u/r", "srv"}, nil, ""},
		{"uvx url", "uvx", []string{"--from", "https://example.com/x.whl", "srv"}, nil, ""},
		{"uvx path", "uvx", []string{"--from", "./srv", "srv"}, nil, ""},
		{"uv tool run bare", "uv", []string{"tool", "run", "minimax-mcp"}, nil, "minimax-mcp"},
		{"uv tool run exact", "/opt/bin/uv", []string{"tool", "run", "--from", "minimax-mcp==1.0", "minimax"}, nil, ""},
		// a pinned install covers a bare name, because the launcher runs the installed copy
		{"uvx install pinned", "uvx", []string{"minimax-mcp"}, uvInstall, ""},
		{"uvx install normalised name", "uvx", []string{"Minimax_MCP"}, uvInstall, ""},
		{"uvx install other package", "uvx", []string{"other-mcp"}, uvInstall, "other-mcp"},
		{"uvx install loose", "uvx", []string{"minimax-mcp"}, []string{"uv", "tool", "install", "minimax-mcp>=0.0.18"}, "minimax-mcp"},
		{"uvx install isolated", "uvx", []string{"--isolated", "minimax-mcp"}, uvInstall, "minimax-mcp"},
		{"uvx install but latest", "uvx", []string{"minimax-mcp@latest"}, uvInstall, "minimax-mcp@latest"},
		{"uvx install but from flag", "uvx", []string{"--from", "minimax-mcp", "minimax"}, uvInstall, "minimax-mcp"},
		{"uvx install with flags", "uvx", []string{"minimax-mcp"}, []string{"uv", "tool", "install", "--python", "3.12", "minimax-mcp==0.0.18"}, ""},
		{"uvx npm install", "uvx", []string{"minimax-mcp"}, []string{"npm", "i", "-g", "minimax-mcp@1.0.0"}, "minimax-mcp"},
		{"uvx install from flag", "uvx", []string{"minimax-mcp"}, []string{"uv", "tool", "install", "--from", "minimax-mcp==0.0.18", "minimax"}, ""},
		{"uvx install not uv tool", "uvx", []string{"minimax-mcp"}, []string{"pip", "install", "minimax-mcp==0.0.18"}, "minimax-mcp"},
		// npx can fetch a newer copy even with a global install (bin name differs from package), so npm installs never count
		{"npx global install still warns", "npx", []string{"-y", "@scope/server"}, npmInstall, "@scope/server"},
		{"npx global install short", "npx", []string{"server"}, []string{"npm", "i", "--global", "server@1.0.0"}, "server"},
		{"npm exec global install still warns", "npm", []string{"exec", "--", "@scope/server"}, npmInstall, "@scope/server"},
		{"bunx ignores global install", "bunx", []string{"@scope/server"}, npmInstall, "@scope/server"},
		{"pnpm dlx ignores global install", "pnpm", []string{"dlx", "@scope/server"}, npmInstall, "@scope/server"},
		// not launchers
		{"plain binary", "/usr/local/bin/minimax-mcp", []string{"--port", "1"}, nil, ""},
		{"node script", "node", []string{"server@latest"}, nil, ""},
		{"npm run", "npm", []string{"run", "server"}, nil, ""},
		{"launcher with no spec", "npx", []string{"--yes"}, nil, ""},
		{"remote", "", nil, nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := ServerConfig{Command: tc.command, Args: tc.args, Install: tc.install}
			got, unpinned := cfg.unpinnedPackage()
			if got != tc.want || unpinned != (tc.want != "") {
				t.Fatalf("unpinnedPackage(%q %q, install %q) = %q, %v; want %q", tc.command, tc.args, tc.install, got, unpinned, tc.want)
			}
		})
	}
}

const unpinnedWarn = "no exact version"

func TestLoadWarnsOnUnpinnedLauncher(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
		warn bool
	}{
		{"unpinned", []string{"-y", "@scope/server@latest"}, true},
		{"pinned", []string{"-y", "@scope/server@1.2.3"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs syncBuffer
			l := NewLoader(LoaderConfig{Logger: slog.New(slog.NewTextHandler(&logs, nil))})
			t.Cleanup(func() { _ = l.Close() })
			if err := l.StartDirect(t.Context(), map[string]ServerConfig{"srv": {Command: "/nonexistent/npx", Args: tc.args}}); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(logs.String(), "failed to start") {
				t.Fatalf("the server did not reach the loader: %s", logs.String())
			}
			if got := strings.Contains(logs.String(), unpinnedWarn); got != tc.warn {
				t.Fatalf("unpinned WARN logged = %v, want %v: %s", got, tc.warn, logs.String())
			}
			if tc.warn && !strings.Contains(logs.String(), "spec=@scope/server@latest") {
				t.Fatalf("WARN does not name the spec: %s", logs.String())
			}
		})
	}
}

func TestAddServerWarnsOnUnpinnedLauncher(t *testing.T) {
	t.Parallel()
	var logs syncBuffer
	l := NewLoader(LoaderConfig{Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	t.Cleanup(func() { _ = l.Close() })
	_ = l.AddServer(t.Context(), "srv", tools.MCPServerSpec{Command: "/nonexistent/uvx", Args: []string{"minimax-mcp"}})
	if !strings.Contains(logs.String(), unpinnedWarn) {
		t.Fatalf("no unpinned WARN for a runtime addition: %s", logs.String())
	}
}

func TestReconnectDoesNotRepeatUnpinnedWarn(t *testing.T) {
	t.Parallel()
	// A working stdio server whose basename is a launcher, so the load WARNs and reconnect succeeds.
	launcherPath := filepath.Join(t.TempDir(), "npx")
	if err := os.WriteFile(launcherPath, []byte("#!/bin/sh\n"+lifetimeServerScript+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var logs syncBuffer
	l := NewLoader(LoaderConfig{Logger: slog.New(slog.NewTextHandler(&logs, nil)), CacheDir: t.TempDir()})
	t.Cleanup(func() { _ = l.Close() })
	if err := l.StartDirect(t.Context(), map[string]ServerConfig{"fixture": {Command: launcherPath, Args: []string{"server"}}}); err != nil {
		t.Fatal(err)
	}
	if !l.Has("fixture.ping") {
		t.Fatalf("fixture did not start: %s", logs.String())
	}
	if n := strings.Count(logs.String(), unpinnedWarn); n != 1 {
		t.Fatalf("load logged %d unpinned WARNs, want 1: %s", n, logs.String())
	}
	if err := l.reconnect(t.Context(), "fixture"); err != nil {
		t.Fatal(err)
	}
	if !l.Has("fixture.ping") {
		t.Fatal("fixture did not come back after reconnect")
	}
	if n := strings.Count(logs.String(), unpinnedWarn); n != 1 {
		t.Fatalf("reconnect repeated the unpinned WARN (%d total): %s", n, logs.String())
	}
}
