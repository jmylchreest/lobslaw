# Host Binary Requirements

Some skills (`gog`, `gh`, `kubectl`-wrapping skills, etc.) need a CLI binary on the host. Lobslaw doesn't expose a generic "install any binary" tool to the agent, as that would be too coarse a power. Instead, host binaries are installed **as a side-effect of installing a skill that declares them**.

## How it works

A clawhub-format skill bundle declares its host binary requirements in its front-matter:

```yaml
---
name: gog
metadata:
  clawdbot:
    requires:
      bins: [gog]
    install:
      - id: brew
        kind: brew
        formula: steipete/tap/gogcli
        bins: [gog]
      - id: apt
        kind: apt
        package: gogcli
        bins: [gog]
        sudo: true
---
```

When the operator runs `clawhub_install steipete/gog`, the install pipeline:

1. Verifies the bundle (existing ed25519 sig check).
2. For each `requires.bins` entry: checks PATH first (baked image, bind-mount, prior install: any of these short-circuit the install).
3. If missing: picks the matching `install[]` spec for the host (linux/darwin, distro, arch) and runs it via the corresponding manager.
4. Materializes the synthetic skill registration so the agent can call `gog`.

No operator-side `[[binary]]` config. The bundle is the trust gate; granting `clawhub_install` for a slug grants whatever the bundle declares as host requirements.

## Manager pool

| Manager | OS | Sudo? | Hosts (egress role: `binaries-install`) |
|---|---|---|---|
| `apt` | linux (debian/ubuntu) | yes | deb.debian.org, archive.ubuntu.com, … |
| `brew` | darwin | **no** (refuses sudo) | formulae.brew.sh, github.com, ghcr.io |
| `pacman` | linux (arch) | yes | mirror.archlinux.org, geo.mirror.pkgbuild.com |
| `dnf` | linux (fedora/rhel) | yes | mirrors.fedoraproject.org, … |
| `apk` | linux (alpine) | yes | dl-cdn.alpinelinux.org |
| `pipx` | any | no | pypi.org, files.pythonhosted.org |
| `uvx` | any | no | pypi.org (runs `uv tool install`) |
| `npm` | any | no | registry.npmjs.org |
| `cargo` | any | no | crates.io |
| `go-install` | any | no | proxy.golang.org |
| `curl-sh` | any (POSIX) | optional | the script's URL host (per-spec) |

## Install prefix

User-mode managers write into `[security] binary_install_prefix` (default `/lobslaw/usr/local`):

| Manager | How prefix is honoured |
|---|---|
| `npm` | `--prefix=$prefix` |
| `cargo` | `--root=$prefix` |
| `go-install` | `GOBIN=$prefix/bin` env |
| `uvx` (uv tool install) | `UV_TOOL_BIN_DIR=$prefix/bin UV_TOOL_DIR=$prefix/uv-tools` env |
| `pipx` | `PIPX_HOME=$prefix/pipx PIPX_BIN_DIR=$prefix/bin` env |
| `curl-sh` | `LOBSLAW_INSTALL_PREFIX=$prefix` env (script honours or doesn't) |
| System managers | Ignored: they write to system paths. Only meaningful when lobslaw runs as root inside a container with a durable rootfs. |

The default `/lobslaw/usr/local` is FHS-aligned for "operator-installed locally," distinct from `/usr/bin` (the image-baked baseline). Skill subprocess `PATH` puts `/lobslaw/usr/local/bin` first, so a runtime install wins over an image-baked tool of the same name.

## Installer environment and sandbox

Installers and bootstraps never inherit the node's environment. They see only `PATH`, the locale and timezone variables, `TERM`, `SSL_CERT_FILE`, `SSL_CERT_DIR` and the usual proxy variables (`HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` and their lower-case forms), plus the variables the manager itself needs for the prefix. Provider keys, the memory key and every other secret stay out. `HOME` is replaced with `$prefix/home`, so tool caches (`~/.cache/pip`, `~/.npm`, `~/.cargo`) land inside the install prefix.

On Linux every user-mode install and bootstrap also runs under Landlock with `NoNewPrivs`:

- Read and execute: `/usr`, `/bin`, `/sbin`, `/lib`, `/lib64` and `/opt`.
- Read only: the CA trust, name resolution and account files under `/etc` (`/etc/ssl`, `/etc/ca-certificates`, `/etc/pki`, `/etc/resolv.conf`, `/etc/hosts`, `/etc/nsswitch.conf`, `/etc/passwd`, `/etc/group`, `/etc/gitconfig`) and the harmless device nodes. The rest of `/etc`, including `/etc/lobslaw`, is unreadable.
- Read and write: `/tmp`, `/dev/null`, `/dev/full`, `/dev/shm` and the install prefix (also executable).
- Nothing else. The node's data and config directories, other home directories and `/proc` are unreadable, so an install hook cannot read the memory key file, raft state or the node's own environment.

Where this cannot be enforced, the install is refused rather than run unconfined. That covers non-Linux hosts, kernels without Landlock, and a missing `binary_install_prefix`. The error tells you to pre-install the tool or set the prefix. Boot-time auto-install logs the refusal and carries on.

Two consequences to plan for. A `cargo` that came from `rustup` keeps its toolchains in the real home directory, which the sandbox hides, so use a distribution-packaged `cargo` or pre-install. Network access is not restricted by the sandbox, and installer traffic does not yet go through the `binaries-install` egress role.

## Pinned bootstraps

With `bootstrap_managers=true`, a missing `brew` or `uvx` can be installed first. Both are pinned, and a bootstrap recipe without a pin is refused:

| Manager | Pin |
|---|---|
| `uvx` | the versioned installer at `https://astral.sh/uv/<version>/install.sh`, checked against a SHA-256 before it runs, installed into `$prefix/bin` |
| `brew` | a fixed commit of `Homebrew/brew`, fetched alone and verified with `git rev-parse HEAD`; an existing `$prefix/Homebrew` at another commit is refused |

Bumping a pin is a code change that updates the version and hash together.

## Sudo

`sudo: true` requires **passwordless** sudo to be pre-configured on the host. The runtime probes with `sudo -n true` first; if that fails the install errors out with:

```
install requires sudo but lobslaw is not root and passwordless sudo is not configured
```

User-mode managers (`brew`, `npm`, `cargo`, `go-install`, `uvx`, `pipx`) reject `sudo: true` at validation time, since that combination is almost always a typo, and brew explicitly refuses to run as root. `curl-sh` is the exception (the script may genuinely need root) and accepts sudo opt-in.

Sudo and system-manager installs (`apt`, `dnf`, `pacman`, `apk`, and `curl-sh` with `sudo: true`) get the same allowlisted environment but run **unsandboxed**. `sudo` cannot run under `NoNewPrivs` and these installs must write outside the prefix. They are the operator's own declarations, so only declare them for bundles you trust.

Inside Docker the lobslaw process is typically root within the container, so sudo is a no-op there.

## Rootless guidance

For "no host sudo, ever":

- Bundles that ship only user-mode install methods (npm/cargo/go-install/uvx/pipx/curl-sh) work directly.
- For bundles with system-mode methods, either run inside a container (where root-within-container is fine) or pre-install the binary via your normal package manager, and the install pipeline detects it on PATH and skips.

The validator catches an explicit footgun: if a bundle declares `sudo: true` on a user-mode manager, the install fails fast with a "sudo:true is not meaningful for this manager" error.

## Skill `requires_binary`

For lobslaw-native skills (manifest.yaml format, not clawhub format), the manifest can declare:

```yaml
requires_binary:
  - gh
  - jq
```

The invoker pre-spawns: `LookPath` against `$prefix/bin:$PATH` for each entry. If any are missing, refuses to spawn with a structured error pointing at the install path.

## Reference

- `internal/binaries/`: Satisfier + Manager interface + per-manager implementations
- `internal/clawhub/`: bundle format + install pipeline
- `pkg/config/config.go`: `SecurityConfig.BinaryInstallPrefix`
- `internal/skills/skill.go`: `Manifest.RequiresBinary`
- `internal/skills/invoker.go`: pre-spawn check + PATH injection
