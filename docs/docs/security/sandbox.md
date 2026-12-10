---
sidebar_position: 6
---

# Sandbox

How `internal/sandbox` isolates tool subprocesses from the host.

## TL;DR

A sandboxed tool runs with **layered defences**, each a separate kernel mechanism:

1. **User + PID + mount + (optionally) network namespace** via `syscall.SysProcAttr.Cloneflags`.
2. **Path canonicalisation + containment** (`CanonicalizeAndContain`) — no symlink-out, no `..`, no hardlink escape.
3. **Policy validation** — `Policy.Validate` rejects relative paths, read-only-outside-allowed, negative quotas.
4. **`NoNewPrivs` + Landlock LSM + dropped capabilities + seccomp BPF deny-list**: installed via the `lobslaw sandbox-exec` reexec helper.
5. **nftables egress filtering for isolated skills and MCP servers**: netns rules dropping non-loopback traffic; proxy access goes through a loopback relay to the smokescreen UDS.
6. **cgroup v2 CPU/memory limits** — deferred. `WaitDelay = 500ms` already bounds wall-clock.
7. **An enforcement report**: which of the above actually applied to each call, and `[sandbox] require` to refuse rather than run with less.

Every layer composes; none replaces another.

## Threat target

A compromised or malicious tool subprocess, invoked by the agent, with access to only what the operator explicitly allowed. This is **defence-in-depth against tool misbehaviour**, not a sovereign security boundary.

Out of scope: kernel exploits, hardware side-channels, the agent itself being compromised.

## What stops what

| Attack | Defeated by |
|---|---|
| Tool reads `/etc/passwd` it was never allowed | Private root + Landlock |
| Tool lists or `stat`s host paths it was never granted | Private root (skills and stdio MCP servers) |
| Tool writes outside `allowed_paths` | Landlock |
| Tool `mount`s tmpfs over `/tmp` to spoof caches | seccomp (`mount`) + mount namespace |
| Tool calls `ptrace` on the agent | seccomp (`ptrace`) + PID namespace |
| Tool `execve`s a setuid binary to escalate | NoNewPrivs |
| Tool loads a kernel module | seccomp (`init_module`) |
| Tool exfiltrates via `bpf()` / `keyctl()` | seccomp (`bpf`, `keyctl`) |
| Symlink traversal to `/etc/passwd` | `CanonicalizeAndContain` |
| Allowed file hardlinked to the agent's DB | `RequireSingleLink` (st_nlink check; opt-in) |
| Tool stalls forever keeping stdio open | `WaitDelay = 500ms` |
| Tool exfiltrates via DNS to attacker.com | egress ACL on smokescreen + (optional) nftables |
| Root inside the tool's user namespace rewrites its own nftables rules | Capability drop (and no capabilities regained on `execve`) |
| Tool signals lobslaw or another process of the same user | Landlock signal scope (kernel 6.12 or later) |
| Tool connects to a host service on an abstract unix socket | Landlock abstract-socket scope (kernel 6.12 or later) |
| Isolated tool reaches a host outside its `network` list over TCP, UDP or raw sockets | Network namespace + nftables; only the proxy, and so the ACL, is reachable |
| Tool makes a nested user namespace to regain capabilities | Seccomp refuses `clone` with any `CLONE_NEW*` flag and `clone3` outright |

## What the sandbox doesn't cover

### Prompt injection

The sandbox controls what a tool **can do once it's running**. It does not judge whether the tool should have been invoked, or whether the arguments make sense for the user's actual intent.

Prompt-injection defence lives in four other places:

| Mechanism | File | Purpose |
|---|---|---|
| [Hardline floor](/security/hardline-floor) | `internal/policy/hardline.go` | Compiled-in refusals no configuration disables |
| Policy engine | `internal/policy/engine.go` | `tool:exec` rules — deny or `require_confirmation` |
| PreToolUse hooks | `internal/hooks/dispatcher.go` | Arbitrary code blocking based on turn intent |
| Registry constraints | `internal/compute/registry.go` | `allowed_paths`, argv templates, param shapes |

The floor is not a boundary — a shell reaches those paths by other means, which is what the
sandbox is for. It means a misconfigured policy cannot reach `rm -rf /`.

For tools with broad capabilities (anything that writes, executes, or sends data off the host), `require_confirmation` is the correct defence — not tighter sandboxing.

### Pathname Unix sockets

Unix sockets at a filesystem path are not network-namespaced, and neither Landlock nor seccomp can filter a `connect` by path. Skills and stdio MCP servers run in a private root that holds only their granted paths, so host sockets under `/run` and `/var/run` don't exist for them. Two gaps remain. Sockets under a granted path stay reachable, and that includes `/tmp` (X11, `ssh-agent`, `tmux`). And `shell_command`, or any tool on a host that refuses user namespaces, keeps the host's tree. Such a tool can reach `systemd-resolved` or D-Bus (DNS lookups that bypass the egress proxy and its ACL), local HTTP-over-socket daemons, and `/var/run/docker.sock` if the service user is in the `docker` group, which is host root. Keep the service user out of the `docker` group.

## Architecture: why a reexec helper?

Three of the enforcement steps (**NoNewPrivs, Landlock, seccomp**) must be installed in the target process, **between `fork()` and `execve()`**. Applying them to the Go parent poisons the parent. Go's stdlib has no post-fork-pre-exec hook beyond `SysProcAttr` fields, which don't include Landlock or seccomp.

The standard solution (used by runc, containerd, podman) is the **reexec helper pattern**:

```
Parent (lobslaw agent)
  │  sandbox.Apply rewrites cmd:
  │    cmd.Path = /proc/self/exe
  │    argv     = ["lobslaw", "sandbox-exec", "--", "/real/tool", ...]
  │    env     += LOBSLAW_SANDBOX_POLICY=<base64>
  │
  └──► clone() with CLONE_NEWUSER|NEWNS|NEWPID|...
         │
         └──► execve(/proc/self/exe sandbox-exec ...)
                │
                ├── prctl(PR_SET_NO_NEW_PRIVS, 1)
                ├── (netns) loopback up, start the proxy relay
                ├── landlock_create_ruleset + add_rule + restrict_self
                ├── installNetfilter (when requested, inside child netns)
                ├── drop every capability
                ├── seccomp(SET_MODE_FILTER, TSYNC, &bpf)
                ├── write the enforcement report to the parent
                └──► execve(/real/tool, args, env)
                        │
                        └── Tool runs with supported, requested enforcement
```

`lobslaw sandbox-exec` is a hidden subcommand of the main binary. `sandbox.Apply` rewrites any `exec.Cmd` whose Policy carries an enforcement field to invoke `/proc/self/exe sandbox-exec --` followed by the original target + argv. The child reads the serialised policy from `$LOBSLAW_SANDBOX_POLICY`, performs the requested installs, unsets the env var, then `execve`s the actual tool.

**Namespaces stay separate** — `Apply` applies `CLONE_NEW*` via `SysProcAttr.Cloneflags` directly. Policies that only ask for namespaces don't pay reexec cost.

This technique is what the active [Go proposal #68595](https://github.com/golang/go/issues/68595) replicates. Until that lands, we do it ourselves.

## Library choices

| Layer | Library | Why |
|---|---|---|
| Landlock ruleset build | `github.com/landlock-lsm/go-landlock` | Pure Go, ergonomic, maintained by Landlock authors |
| Seccomp BPF filter | `github.com/elastic/go-seccomp-bpf` | Pure Go, production-used, CGO=0 |
| NoNewPrivs install | `golang.org/x/sys/unix.Prctl` | Stdlib-adjacent |

CGO is disabled for the lobslaw binary; all sandbox primitives are pure Go.

## nftables egress

Skills with a non-empty `network` host list must declare top-level `network_isolation: true`. A false or unset value fails manifest loading: `HTTP_PROXY` alone is advisory, since a subprocess can ignore it.

A fresh network namespace has no route out. nftables adds rules dropping non-loopback packets, while the tool reaches smokescreen through the Unix-domain socket configured by `[security] egress_uds_path`. Most HTTP libraries cannot use a `unix://` proxy, so the sandbox helper starts a small relay inside the namespace: it listens on `127.0.0.1` and copies bytes to the socket, and the tool's `HTTPS_PROXY` points at it. Any runtime that honours `HTTPS_PROXY` works with no adapter; one that ignores it has no network, which is the safe failure. Node's built-in `fetch` needs Node 24 or later for that. Smokescreen applies the tool's hostname ACL, and still checks the role and secret the tool sends, so a tool cannot use another role's allowlist. An empty or omitted `network` list remains valid without isolation and does not guarantee offline execution.

The rules run only inside the subprocess's network namespace, leaving smokescreen in the host namespace. Landlock covers filesystem access only; its network rules would restrict TCP ports, not addresses, and would not cover UDP or raw sockets. Rule generation lives in `internal/sandbox/netfilter/rules.go`; apply is `internal/sandbox/netfilter/apply_linux.go` (no-op on other OSes).

## Seeing what applied

Landlock is best-effort: on a kernel without it the filesystem restriction silently does nothing. Three things stop that being silent.

- **Boot.** The node warns once for each mechanism that tool policies use and the host lacks.
- **Each call.** The helper records which layers applied. `lobslaw trace <turn>` shows them in its `CONFINEMENT` column (for example `no_new_privs landlock:v5/12 seccomp:31`; `none` means the tool had no sandbox), and the node logs a WARN, once per tool and mechanism, when a tool ran with less than its policy asked for. Tracing is off by default, and no audit entry is written per tool call.
- **Refusing.** `[sandbox] require = ["landlock", "seccomp"]` makes a tool that would run without a listed mechanism fail instead, before its code starts. A tool with no policy is refused too. The node also refuses to start on a host that lacks one. See [configuration](/configuration/reference#sandbox).

## Shared memory

A tool in its own user namespace that is granted `/dev/shm`, as the `devices` preset does, gets an empty one of its own rather than the host's, so it shares no shared-memory names with lobslaw, other tools or signal-cli. A tool whose policy also grants something inside `/dev/shm`, or all of `/dev`, keeps the host's. `shell_command` runs without a user namespace and still uses the host's `/dev/shm`.

Likewise, a tool in its own PID namespace and private root that is granted `/proc` on its own gets a fresh `/proc` for that namespace, showing only the tool's own processes. A tool whose policy also grants something inside `/proc` keeps the host's, as does one without its own PID namespace. signal-cli is granted `/proc` alone, read-only, because the dynamic loader and the JVM need `/proc/self`.

## Protected paths

Some paths are off limits to every tool, whatever its policy grants. While a Signal channel runs, no tool may be granted signal-cli's data directory in any way, and none may be granted write access to anything signal-cli runs: signal-cli itself, its install directory, the Java it runs on or the system's own programs and libraries. lobslaw resolves signal-cli and its Java once, following every link, and runs exactly those, so repointing a link later changes nothing. A grant of a directory above one of them counts. A tool whose policy would grant one, through a preset, `policy.d`, a storage mount or an MCP server's directories, is refused before it starts, and a `policy.d` file that grants one is rejected when it loads.

## Stdio MCP servers

On Linux a stdio MCP server runs under NoNewPrivs, a private root, Landlock, seccomp and dropped capabilities, sees only `PATH`, `HOME` and its own `env`, and can read and execute only the system libraries, its own command's directory and a launcher cache that no other server can reach. `<config-dir>/policy.d/mcp/<name>.toml` widens that. It gets its own user, PID, IPC and UTS namespaces, and falls back to lobslaw's own, with a warning, only on a host that refuses them. `network_isolation = true` also gives it a network namespace and the relay, so that its `networks` list is enforced rather than advisory. The `install` command runs before the server under the same policy and cache. Off Linux a stdio server runs unconfined. See [MCP servers](/configuration/reference#mcpserversname).

A server's tool definitions are pinned: after its session is rebuilt, a tool whose description or schema changed, or that is new, is withheld until the operator approves it with `mcp_approve`. This covers remote servers today.

## What changed on kernels with Landlock ABI 6

Kernel 6.12 and later let the sandbox scope signals and abstract unix sockets to the tool's own domain. When available it is on for every sandboxed tool, with three visible effects:

- `shell_command` cannot signal a process an earlier call started.
- A tool cannot connect to a host abstract unix socket, which includes X11 on its abstract socket and some D-Bus setups. Sockets at a filesystem path are unaffected.
- A policy with no paths now has a Landlock domain, and with it the ptrace restriction a domain carries.

## Reference

- `internal/sandbox/policy.go` — policy struct + validation
- `internal/sandbox/install_linux.go` — apply on Linux
- `internal/sandbox/install_other.go` — chroot+cwd fallback for macOS/BSD
- `internal/sandbox/sandbox-exec.go` — reexec helper subcommand
- `internal/sandbox/netfilter/` — nftables generator + apply
- `cmd/lobslaw/sandbox-exec.go` — hidden CLI entry
