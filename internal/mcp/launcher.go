package mcp

import (
	"path/filepath"
	"slices"
	"strings"
)

// pkgSpec is a registry package request; version is empty for a bare name.
type pkgSpec struct {
	name, version string
	exact         bool
}

// launcher is one package runner's argv grammar.
type launcher struct {
	valueFlags   map[string]bool
	packageFlags map[string]bool
	// runsUVInstalled: a bare positional spec runs a `uv tool install`ed copy, unless a bypass flag is given.
	runsUVInstalled bool
	bypassFlags     map[string]bool
	parse           func(spec string) (pkgSpec, bool)
}

func setOf(keys ...string) map[string]bool {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	return m
}

// npm config flags that take a value; npm exec's -p is --parseable, so only npx adds it.
var npmValueFlags = []string{"--package", "-c", "--call", "-w", "--workspace", "--registry", "--cache",
	"--prefix", "--userconfig", "--globalconfig", "--loglevel", "--script-shell", "--node-options", "--allow-scripts"}

// npm launchers reuse no install pins: npx still fetches when a global package's bin name differs from its name.
var npmExec = launcher{
	valueFlags:   setOf(npmValueFlags...),
	packageFlags: setOf("--package"),
	parse:        parseNPMSpec,
}

var npx = launcher{
	valueFlags:   setOf(append([]string{"-p"}, npmValueFlags...)...),
	packageFlags: setOf("-p", "--package"),
	parse:        parseNPMSpec,
}

var bunx = launcher{
	valueFlags:   setOf("-p", "--package", "--cwd", "--env-file", "--minimum-release-age"),
	packageFlags: setOf("-p", "--package"),
	parse:        parseNPMSpec,
}

// pnpm dlx always fetches; pnpm exec runs only project binaries, so it is not a launcher.
var pnpmDlx = launcher{
	valueFlags: setOf("--package", "--allow-build", "--minimum-release-age", "--minimum-release-age-exclude",
		"--cpu", "--os", "--libc", "-C", "--dir", "--reporter", "--loglevel"),
	packageFlags: setOf("--package"),
	parse:        parseNPMSpec,
}

// uvx runs the installed copy by default; @latest and --isolated skip it (docs.astral.sh/uv/concepts/tools).
var uvx = launcher{
	valueFlags: setOf("--allow-insecure-host", "--trusted-host", "-b", "--build-constraints", "--build-constraint",
		"--cache-dir", "--color", "--config-file", "-C", "--config-setting", "--config-settings", "--config-settings-package",
		"-c", "--constraints", "--constraint", "--default-index", "--directory", "--env-file", "--exclude-newer",
		"--exclude-newer-package", "--extra-index-url", "-f", "--find-links", "--fork-strategy", "--from", "--index",
		"--index-strategy", "-i", "--index-url", "--keyring-provider", "--link-mode", "--no-binary-package",
		"--no-build-isolation-package", "--no-build-package", "--no-sources-package", "--overrides", "--override",
		"--prerelease", "--prerelease-package", "--project", "-p", "--python", "--python-platform", "--refresh-package",
		"--reinstall-package", "--resolution", "--torch-backend", "--upgrade-group", "-P", "--upgrade-package",
		"-w", "--with", "--with-editable", "--with-requirements"),
	packageFlags:    setOf("--from"),
	runsUVInstalled: true,
	bypassFlags:     setOf("--isolated"),
	parse:           parseUVSpec,
}

var launchers = map[string]launcher{
	"npx":         npx,
	"npm exec":    npmExec,
	"npm x":       npmExec,
	"bunx":        bunx,
	"bun x":       bunx,
	"pnpm dlx":    pnpmDlx,
	"pnpx":        pnpmDlx,
	"pnx":         pnpmDlx,
	"uvx":         uvx,
	"uv tool run": uvx,
}

// launcherFor matches a command and up to two subcommand words ("uv tool run").
func launcherFor(command string, args []string) (launcher, []string, bool) {
	key := filepath.Base(command)
	for i := 0; ; i++ {
		if l, ok := launchers[key]; ok {
			return l, args[i:], true
		}
		if i == len(args) || i == 2 {
			return launcher{}, nil, false
		}
		key += " " + args[i]
	}
}

type scanned struct {
	flagSpecs, flags []string
	positional       string
}

func (s scanned) has(set map[string]bool) bool {
	return slices.ContainsFunc(s.flags, func(f string) bool { return set[f] })
}

// scan reads flags the way the launcher's CLI does and stops at the first positional,
// because what follows belongs to the command it runs.
func (l launcher) scan(args []string) scanned {
	var s scanned
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				s.positional = args[i+1]
			}
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			s.positional = arg
			break
		}
		s.flags = append(s.flags, arg)
		flag, value, inline := strings.Cut(arg, "=")
		if !l.valueFlags[flag] {
			continue
		}
		if !inline {
			if i+1 == len(args) {
				break
			}
			i++
			value = args[i]
		}
		if l.packageFlags[flag] {
			s.flagSpecs = append(s.flagSpecs, value)
		}
	}
	return s
}

// unpinnedPackage returns the first package spec a launcher command runs without an exact version.
// Git, URL and path specs carry no registry version and are left alone.
func (cfg ServerConfig) unpinnedPackage() (string, bool) {
	l, args, ok := launcherFor(cfg.Command, cfg.Args)
	if !ok {
		return "", false
	}
	s := l.scan(args)
	specs, byFlag := s.flagSpecs, len(s.flagSpecs) > 0
	if !byFlag && s.positional != "" {
		specs = []string{s.positional}
	}
	for _, raw := range specs {
		p, ok := l.parse(raw)
		if !ok || p.exact {
			continue
		}
		if !byFlag && p.version == "" && l.runsUVInstalled && !s.has(l.bypassFlags) && uvInstallPins(cfg.Install, p.name) {
			continue
		}
		return raw, true
	}
	return "", false
}

// uvInstallPins reports whether install is `uv tool install` of name at an exact version.
func uvInstallPins(install []string, name string) bool {
	if len(install) < 3 || filepath.Base(install[0]) != "uv" || install[1] != "tool" || install[2] != "install" {
		return false
	}
	s := uvx.scan(install[3:])
	specs := s.flagSpecs
	if len(specs) == 0 {
		specs = []string{s.positional}
	}
	return slices.ContainsFunc(specs, func(raw string) bool {
		p, ok := uvx.parse(raw)
		return ok && p.exact && p.name == name
	})
}

// parseNPMSpec splits at the last "@", so a scope's leading "@" never reads as a version.
func parseNPMSpec(spec string) (pkgSpec, bool) {
	name, version, ok := strings.CutLast(spec, "@")
	if !ok || name == "" {
		name, version = spec, ""
	}
	if !npmRegistryName(name) {
		return pkgSpec{}, false
	}
	return pkgSpec{name: name, version: version, exact: exactSemver(version)}, true
}

// npmRegistryName rejects git, URL, alias, tarball and path specs.
func npmRegistryName(name string) bool {
	if name == "" || strings.ContainsAny(name, ":\\#") || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "~") ||
		strings.HasSuffix(name, ".tgz") || strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tar") {
		return false
	}
	if scoped, ok := strings.CutPrefix(name, "@"); ok {
		scope, pkg, ok := strings.Cut(scoped, "/")
		return ok && scope != "" && pkg != "" && !strings.Contains(pkg, "/")
	}
	// An unscoped name with a slash is GitHub shorthand (user/repo) or a path.
	return !strings.Contains(name, "/")
}

// exactSemver reports whether v is one SemVer 2.0.0 version, after the "="
// or "v" npm also accepts; npm reads anything else, shorter forms
// included, as a range.
func exactSemver(v string) bool {
	v = strings.TrimPrefix(strings.TrimPrefix(v, "="), "v")
	v, build, hasBuild := strings.Cut(v, "+")
	core, pre, hasPre := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	return len(parts) == 3 && !slices.ContainsFunc(parts, func(p string) bool { return !semverNumber(p) }) &&
		(!hasPre || semverIdentifiers(pre, true)) &&
		(!hasBuild || semverIdentifiers(build, false))
}

// semverIdentifiers checks dot-separated prerelease or build identifiers:
// non-empty, [0-9A-Za-z-] only, and in a prerelease no leading zero on a
// number.
func semverIdentifiers(s string, prerelease bool) bool {
	for id := range strings.SplitSeq(s, ".") {
		if id == "" || strings.ContainsFunc(id, func(r rune) bool {
			return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-')
		}) {
			return false
		}
		if prerelease && allDigits(id) && !semverNumber(id) {
			return false
		}
	}
	return true
}

// semverNumber is a numeric identifier: digits with no leading zero.
func semverNumber(s string) bool {
	return allDigits(s) && (s == "0" || s[0] != '0')
}

func allDigits(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
}

// parseUVSpec treats "==" or "===" without a wildcard, or uvx's "pkg@<version>" other than latest, as exact.
func parseUVSpec(spec string) (pkgSpec, bool) {
	if spec == "" || strings.Contains(spec, "://") || strings.HasPrefix(spec, "git+") || strings.HasPrefix(spec, "file:") ||
		strings.ContainsAny(spec, "/\\") || strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "~") ||
		strings.HasSuffix(spec, ".whl") || strings.HasSuffix(spec, ".tar.gz") {
		return pkgSpec{}, false
	}
	p := pkgSpec{name: spec}
	if name, version, ok := strings.Cut(spec, "=="); ok {
		p.name, p.version = name, strings.TrimPrefix(version, "=")
		p.exact = p.version != "" && !strings.ContainsAny(p.version, "*,;<>!~= ")
	} else if name, version, ok := strings.CutLast(spec, "@"); ok {
		p.name, p.version = name, version
		p.exact = version != "" && version != "latest"
	} else if i := strings.IndexAny(spec, "<>!~=;, "); i >= 0 {
		p.name, p.version = spec[:i], spec[i:]
	}
	p.name, _, _ = strings.Cut(p.name, "[")
	// PEP 503: case and runs of "-", "_", "." are insignificant.
	p.name = strings.Join(strings.FieldsFunc(strings.ToLower(p.name), func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || r == ' '
	}), "-")
	return p, p.name != ""
}
