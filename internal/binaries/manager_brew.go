package binaries

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"

	"github.com/jmylchreest/lobslaw/pkg/textutil"
)

type brewManager struct {
	httpClient *http.Client
	prefix     string
}

func (brewManager) Name() string   { return "brew" }
func (brewManager) UserMode() bool { return true }

func (brewManager) Hosts(_ InstallSpec) []string {
	return []string{
		"formulae.brew.sh",
		"github.com",
		"objects.githubusercontent.com",
		"ghcr.io",
		"pkg-containers.githubusercontent.com",
		"raw.githubusercontent.com",
	}
}

func (brewManager) Available(_ context.Context) bool {
	_, err := exec.LookPath("brew")
	return err == nil
}

func (m brewManager) Install(ctx context.Context, spec InstallSpec, runner ProcessRunner, log *slog.Logger) error {
	args := append([]string{"install", spec.Package}, spec.Args...)
	env := brewEnv(spec.Args, m.prefix)
	return runManagerCmdEnv(ctx, runner, log, "brew", false, args, env)
}

// BootstrapURL is informational: the bootstrap skips install.sh and
// fetches the pinned commit of the brew repo directly, because
// install.sh hardcodes /home/linuxbrew/.linuxbrew as the prefix in
// non-interactive mode.
func (m brewManager) BootstrapURL() string { return knownBootstraps["brew"].URL }

// Bootstrap installs Homebrew at the satisfier's install prefix
// (typically /lobslaw/usr/local) by fetching one pinned commit of the
// upstream repo and symlinking the brew binary. Skips install.sh
// because it ignores HOMEBREW_PREFIX on Linux non-interactive runs.
//
// Trade-off: brew's pre-built bottles are linker-pinned to
// /home/linuxbrew/.linuxbrew (or /usr/local on intel mac, etc.).
// Installing at a non-default prefix forces source builds for any
// formula whose bottle doesn't match. For Go-only formulae this is
// fast; heavy native-dep formulae (numpy, ffmpeg) compile slowly.
// Operators wanting bottles use a different deployment strategy
// (volume-mount /home/linuxbrew, or a separate brew-tools sidecar).
func (m brewManager) Bootstrap(ctx context.Context, satisfier *Satisfier) error {
	prefix := satisfier.prefix
	if prefix == "" {
		return errors.New("binaries: brew bootstrap requires Satisfier prefix (e.g. /lobslaw/usr/local)")
	}
	recipe := knownBootstraps["brew"]
	if err := recipe.gitPin("brew"); err != nil {
		return err
	}

	if pf, ok := satisfier.runner.(preflightRunner); ok {
		if err := pf.preflight(); err != nil {
			return err
		}
	}

	repoDir := prefix + "/Homebrew"
	env := installEnv(prefix, nil)
	if _, err := os.Stat(repoDir); err != nil {
		if err := fetchPinnedRepo(ctx, satisfier.runner, env, recipe, repoDir); err != nil {
			_ = os.RemoveAll(repoDir)
			return err
		}
	}
	// DECISION: an existing checkout at another commit is refused, not trusted, so an unpinned tree is never linked as brew.
	if head, err := gitHead(ctx, satisfier.runner, env, repoDir); err != nil {
		return err
	} else if head != recipe.Commit {
		return fmt.Errorf("brew bootstrap: %s is at %s, pinned %s (%s); remove it to re-bootstrap", repoDir, head, recipe.Commit, recipe.Version)
	}

	binDir := prefix + "/bin"
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return fmt.Errorf("brew bootstrap: mkdir bin: %w", err)
	}
	linkPath := binDir + "/brew"
	target := repoDir + "/bin/brew"
	if existing, err := os.Readlink(linkPath); err == nil && existing == target {
		// Already linked.
	} else {
		_ = os.Remove(linkPath)
		if err := os.Symlink(target, linkPath); err != nil {
			return fmt.Errorf("brew bootstrap: symlink %s → %s: %w", linkPath, target, err)
		}
	}

	satisfier.log.Info("binaries: brew bootstrap ok", "prefix", prefix, "repo", repoDir, "binary", linkPath, "version", recipe.Version, "commit", recipe.Commit)
	if !m.Available(ctx) {
		return fmt.Errorf("binaries: brew bootstrap completed but %s not on PATH — verify $PATH includes %s", linkPath, binDir)
	}
	return nil
}

// fetchPinnedRepo fetches exactly the recipe's commit into dir with no other history.
func fetchPinnedRepo(ctx context.Context, runner ProcessRunner, env []string, recipe bootstrapRecipe, dir string) error {
	steps := [][]string{
		{"init", "--quiet", dir},
		{"-C", dir, "remote", "add", "origin", recipe.URL},
		{"-C", dir, "fetch", "--quiet", "--depth=1", "origin", recipe.Commit},
		{"-C", dir, "-c", "advice.detachedHead=false", "checkout", "--quiet", "FETCH_HEAD"},
	}
	for _, args := range steps {
		if out, err := runner.Run(ctx, "git", args, env); err != nil {
			return fmt.Errorf("brew bootstrap: git %s: %w (output: %s)", args[0], err, textutil.Truncate(out, "…", maxErrorOutputRunes))
		}
	}
	return nil
}

// gitHead returns the full commit id HEAD points at in dir.
func gitHead(ctx context.Context, runner ProcessRunner, env []string, dir string) (string, error) {
	out, err := runner.Run(ctx, "git", []string{"-C", dir, "rev-parse", "HEAD"}, env)
	if err != nil {
		return "", fmt.Errorf("brew bootstrap: git rev-parse: %w (output: %s)", err, textutil.Truncate(out, "…", maxErrorOutputRunes))
	}
	return strings.TrimSpace(out), nil
}

// brewEnv returns the env brew expects when running install/upgrade
// commands at a non-default prefix. HOMEBREW_NO_AUTO_UPDATE keeps
// each install fast; HOMEBREW_NO_ANALYTICS suppresses anonymous
// telemetry; HOMEBREW_NO_INSTALL_FROM_API forces use of the cloned
// tap for formula discovery (the API endpoint serves bottle
// metadata that doesn't apply to our prefix).
func brewEnv(_ []string, prefix string) []string {
	extra := map[string]string{
		"HOMEBREW_NO_AUTO_UPDATE":      "1",
		"HOMEBREW_NO_ANALYTICS":        "1",
		"HOMEBREW_NO_INSTALL_FROM_API": "1",
	}
	if prefix != "" {
		extra["HOMEBREW_PREFIX"] = prefix
	}
	return installEnv(prefix, extra)
}
