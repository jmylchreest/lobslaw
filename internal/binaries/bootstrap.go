package binaries

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"

	"github.com/jmylchreest/lobslaw/pkg/textutil"
)

// bootstrapRecipe is one well-known manager's pinned installer. A
// script recipe (uv) pins a versioned URL by SHA-256; a git recipe
// (brew) pins a commit. A recipe missing its pin is refused.
type bootstrapRecipe struct {
	URL            string
	Version        string
	ChecksumPrefix string // "sha256:<64 hex>" of the script at URL
	Commit         string // 40 hex commit of the repo at URL
	Env            map[string]string
}

const (
	uvVersion      = "0.13.17"
	uvInstallerSum = "sha256:36f357cce9558b7679f91d20c67afb0f8d48f5d782c377683ce72bf85f1142bc"
	brewVersion    = "7.0.21"
	brewCommit     = "013bf00d550d9645bbbb3bc62071157d5069ec9f"
)

// knownBootstraps lists managers we know how to install. To extend,
// add an entry here AND wire BootstrapURL/Bootstrap on the Manager
// implementation in manager_*.go. apt/dnf/pacman/apk are absent
// on purpose, they're OS-level package managers, not installable
// this way.
var knownBootstraps = map[string]bootstrapRecipe{
	"brew": {
		URL:     "https://github.com/Homebrew/brew",
		Version: brewVersion,
		Commit:  brewCommit,
	},
	"uvx": {
		URL:            "https://astral.sh/uv/" + uvVersion + "/install.sh",
		Version:        uvVersion,
		ChecksumPrefix: uvInstallerSum,
		Env:            map[string]string{"UV_NO_MODIFY_PATH": "1"},
	},
}

var (
	sha256PinRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	commitPinRe = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// errUnpinned is returned for a bootstrap recipe without a valid version and pin.
var errUnpinned = errors.New("bootstrap recipe is not pinned")

// scriptPin refuses a script recipe without a version and a SHA-256 pin.
func (r bootstrapRecipe) scriptPin(mgr string) error {
	if r.Version == "" || !sha256PinRe.MatchString(r.ChecksumPrefix) {
		return fmt.Errorf("binaries: bootstrap %q: %w (needs a version and a sha256 pin)", mgr, errUnpinned)
	}
	return nil
}

// gitPin refuses a git recipe without a version and a full commit pin.
func (r bootstrapRecipe) gitPin(mgr string) error {
	if r.Version == "" || !commitPinRe.MatchString(r.Commit) {
		return fmt.Errorf("binaries: bootstrap %q: %w (needs a version and a 40-hex commit)", mgr, errUnpinned)
	}
	return nil
}

// DefaultInstallHosts returns the union of (a) bootstrap installer
// host names and (b) runtime upstream hosts of every Bootstrappable
// manager. The egress builder uses this as the boot-time allowlist
// for the "binaries-install" smokescreen role so that:
//   - The bootstrap fetch (e.g. raw.githubusercontent.com for brew)
//     succeeds without an additional operator config step.
//   - The bootstrapped manager's own installs (e.g. brew pulling
//     formulae from formulae.brew.sh + ghcr.io) succeed without a
//     follow-up config + reload.
//
// Operators with stricter supply-chain requirements override the
// allowlist via [security] binaries_install_hosts (future work).
func DefaultInstallHosts() []string {
	seen := make(map[string]struct{})
	var out []string
	addAll := func(hosts []string) {
		for _, h := range hosts {
			if h == "" {
				continue
			}
			if _, dup := seen[h]; dup {
				continue
			}
			seen[h] = struct{}{}
			out = append(out, h)
		}
	}
	addAll(HostsForBootstrap())
	// Every manager's runtime upstream hosts — not just Bootstrappable
	// ones — need to be on the binaries-install allowlist. ghRelease,
	// for example, fetches from github.com + release-assets CDN even
	// though it doesn't self-bootstrap.
	for _, mgr := range defaultManagers(nil) {
		addAll(mgr.Hosts(InstallSpec{}))
	}
	return out
}

// HostsForBootstrap returns the hostnames the bootstrap recipes
// reach (just the curl-sh installer URLs). Subset of
// DefaultInstallHosts.
func HostsForBootstrap() []string {
	seen := make(map[string]struct{})
	var out []string
	for _, r := range knownBootstraps {
		u, err := url.Parse(r.URL)
		if err != nil || u.Hostname() == "" {
			continue
		}
		h := u.Hostname()
		if _, dup := seen[h]; dup {
			continue
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}
	return out
}

// runBootstrap downloads the recipe's pinned installer, checks its
// SHA-256, runs it via /bin/sh with the recipe's env, and verifies
// the manager is now Available.
func runBootstrap(ctx context.Context, satisfier *Satisfier, mgrName string, client *http.Client) error {
	recipe, ok := knownBootstraps[mgrName]
	if !ok {
		return fmt.Errorf("binaries: no bootstrap recipe for %q", mgrName)
	}
	if err := recipe.scriptPin(mgrName); err != nil {
		return err
	}
	if pf, ok := satisfier.runner.(preflightRunner); ok {
		if err := pf.preflight(); err != nil {
			return err
		}
	}
	if client == nil {
		return fmt.Errorf("binaries: bootstrap %q requires HTTPClient on the satisfier", mgrName)
	}
	body, err := fetchBootstrapBody(ctx, client, recipe.URL)
	if err != nil {
		return fmt.Errorf("binaries: bootstrap %q fetch: %w", mgrName, err)
	}
	got := sha256.Sum256(body)
	if gotSum := "sha256:" + hex.EncodeToString(got[:]); gotSum != recipe.ChecksumPrefix {
		return fmt.Errorf("binaries: bootstrap %q checksum mismatch: got %s, pinned %s", mgrName, gotSum, recipe.ChecksumPrefix)
	}

	tmp, err := os.CreateTemp("", "lobslaw-bootstrap-*.sh")
	if err != nil {
		return fmt.Errorf("binaries: bootstrap %q tempfile: %w", mgrName, err)
	}
	// Best-effort cleanup of the downloaded install script.
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o700); err != nil {
		return err
	}

	extra := maps.Clone(recipe.Env)
	if extra == nil {
		extra = map[string]string{}
	}
	// Per-manager prefix overrides:
	// - brew: uses its hardcoded /home/linuxbrew/.linuxbrew default
	//   in non-interactive mode regardless of HOMEBREW_PREFIX. The
	//   Dockerfile pre-creates that path chown'd to nonroot so the
	//   install succeeds without sudo.
	// - bun, cargo, uv: respect their respective prefix env vars.
	if satisfier.prefix != "" && mgrName != "brew" {
		extra["BUN_INSTALL"] = satisfier.prefix
		extra["CARGO_HOME"] = satisfier.prefix + "/cargo"
	}
	if satisfier.prefix != "" && mgrName == "uvx" {
		extra["UV_INSTALL_DIR"] = satisfier.prefix + "/bin"
	}
	env := installEnv(satisfier.prefix, extra)

	// brew/uv/bun installers all start with #!/bin/bash and use
	// bash-only features (arrays, [[ ]], readarray, etc.). When we
	// invoke them as `/bin/sh script.sh` the shebang is ignored and
	// busybox ash runs the script — which detects the non-bash
	// interpreter and aborts with "Bash is required to interpret
	// this script." Use bash directly when present, fall back to
	// /bin/sh for installers that genuinely need only POSIX.
	interp := "/bin/bash"
	if _, err := os.Stat(interp); err != nil {
		interp = "/bin/sh"
	}
	out, err := satisfier.runner.Run(ctx, interp, []string{tmp.Name()}, env)
	if err != nil {
		return fmt.Errorf("binaries: bootstrap %q %s: %w (output: %s)", mgrName, interp, err, textutil.Truncate(out, "…", maxErrorOutputRunes))
	}
	satisfier.log.Info("binaries: bootstrap ok", "manager", mgrName, "url", recipe.URL, "version", recipe.Version, "output_head", textutil.Truncate(out, "…", maxLogOutputRunes))

	target, ok := satisfier.managers[mgrName]
	if !ok {
		return fmt.Errorf("binaries: bootstrap %q: manager not registered", mgrName)
	}
	if !target.Available(ctx) {
		return fmt.Errorf("binaries: bootstrap %q ran but manager still not on PATH (prefix=%s) — check the installer's script for prefix-handling", mgrName, satisfier.prefix)
	}
	return nil
}

// fetchBootstrapBody downloads a bootstrap installer with a 10MiB
// cap. Returns the body bytes for SHA verification + execution.
func fetchBootstrapBody(ctx context.Context, client *http.Client, urlStr string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, MaxScriptSize+1))
}

// _ keeps slog imported for the runBootstrap log call when
// satisfier.log gets refactored.
var _ = slog.New
