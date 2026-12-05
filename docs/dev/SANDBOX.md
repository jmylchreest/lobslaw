# Sandbox

How `internal/sandbox` isolates tool subprocesses from the host, and why the
architecture looks the way it does.

## TL;DR

A sandboxed tool runs with **layered defences**, each a separate kernel mechanism:

1. **User + PID + mount + (optionally) network namespace** — cheap isolation via `syscall.SysProcAttr.Cloneflags`. Wired.
2. **Path canonicalisation + containment** (`CanonicalizeAndContain`) — no symlink-out, no `..` traversal, no hardlink escape (`RequireSingleLink`). Wired.
3. **Policy validation** — `Policy.Validate` rejects relative paths, read-only-outside-allowed, negative quotas. Wired.
4. **`NoNewPrivs` + Landlock filesystem LSM + seccomp BPF deny-list** — layered enforcement via the `lobslaw sandbox-exec` reexec helper. **Wired (Phase 4.5.5).**
5. **cgroup v2 CPU/memory limits** — deferred; `WaitDelay` already bounds wall-clock.
6. **nftables egress control** — wired for skills declaring `network_isolation: true`; drops non-loopback traffic inside the subprocess's own network namespace.

Every layer composes with every other; none replaces any of the others.

---

## Threat model

Target: **a compromised or malicious tool subprocess, invoked by the agent, with access to only what the operator explicitly allowed.**

The sandbox is a **capability boundary**: it controls *what a running tool can touch*. It is not the layer that decides *whether the tool should have been invoked in the first place* — that's upstream, and is covered below under "What the sandbox doesn't cover".

Not in scope: kernel exploits, hardware side-channels, or the agent itself being compromised. This is a **defence-in-depth against tool misbehaviour**, not a sovereign security boundary.

Concrete attacks we want to stop, and which layer stops them:

| Attack | Defeated by |
|---|---|
| Tool reads `/etc/passwd` it was never allowed | Landlock + mount namespace |
| Tool writes outside `allowed_paths` | Landlock |
| Tool `mount`s a tmpfs over `/tmp` to spoof caches | Seccomp (`mount` in deny-list) + mount namespace |
| Tool calls `ptrace` on the agent | Seccomp (`ptrace` in deny-list) + PID namespace |
| Tool `execve`'s a setuid binary to escalate | NoNewPrivs |
| Tool loads a kernel module | Seccomp (`init_module` in deny-list) |
| Tool exfiltrates via `bpf()` / `keyctl()` | Seccomp (`bpf`, `keyctl` in deny-list) |
| Path that resolves to `/etc/passwd` via symlink | `CanonicalizeAndContain` (EvalSymlinks + containment) |
| Allowed file hardlinked to the agent's DB | `RequireSingleLink` (st\_nlink check; opt-in) |
| Tool stalls forever keeping stdio open | `WaitDelay = 500ms` on `exec.Cmd` |

---

## Which mechanism covers which concern

The parent creates the requested namespaces through `Cloneflags` and supplies
the proxy environment. The reexec helper (`internal/sandbox/install_linux.go`)
then installs the requested kernel restrictions before executing the tool:

| # | Concern | Mechanism | Limit / role |
|---|---|---|---|
| 1 | Privilege escalation across `execve` | `PR_SET_NO_NEW_PRIVS` | Prerequisite for Landlock; prevents gaining privileges through exec |
| 2 | Readable / writable paths | Landlock `RestrictPaths`, per-mount bits | `mountModeAccessFS` preserves r/w/x, so `rx` cannot grant write |
| 3 | Executable paths | Landlock `AccessFSExecute` | Controls `execve` by path; interpreter evaluation is outside this model |
| 4 | Egress from isolated skills | Network namespace + nftables drop-all-but-loopback | Proxy reached through a Unix-domain socket (UDS); no direct route out under the default policy |
| 5 | Egress from non-isolated subprocesses | `HTTP_PROXY` / `HTTPS_PROXY` environment → smokescreen | Advisory: a subprocess can ignore the variables |
| 6 | Allowed hostnames | Smokescreen ACL for `skill/<name>` or `mcp/<name>` | Requires traffic to pass through the proxy |
| 7 | Syscalls | Seccomp BPF deny-list | Denied calls return `-EPERM`, not `SIGSYS` |

**Install ordering is load-bearing:** NoNewPrivs → Landlock → nftables →
seccomp → `execve`. NoNewPrivs is required for Landlock. Landlock comes before
nftables so its filesystem policy also covers the `nft` binary. nftables comes
before seccomp so `nft` can still use netlink and `setsockopt`. Seccomp is last
so a tightened deny-list cannot block Landlock's own syscalls or filter setup.
The network rules run only inside the subprocess's network namespace, never
the host namespace containing lobslaw and smokescreen.

In-process lobslaw HTTP clients use `egress.For(role)`: the proxy is their
transport, rather than an optional environment setting. The `forbidigo` lint
rule blocks direct HTTP client construction outside `internal/egress`. That
path is enforced and is separate from subprocesses that can ignore a proxy.
A skill manifest with non-empty `network` must set top-level
`network_isolation: true`; parsing refuses an advisory allowlist otherwise.
Isolation reaches the proxy through the configured UDS. Runtimes whose HTTP
libraries cannot use `unix://` proxy URLs need an adapter; isolation does not
make those libraries support the transport.

The same proxy listener selects a separate smokescreen configuration for
`remote/<name>` roles used by `remote_ssh` and `remote_scp`. Only that configuration
admits `remoteAllowRanges` (resolved remote addresses or `[[remote]].allow_cidr`).
The shared configuration denies those ranges for every other role, including
Open roles such as `fetch_url` and `artifact`. Smokescreen checks the resolved
address and dials that same address, so a different hostname resolving to a remote
IP cannot bypass the restriction. The denial covers public addresses too.
Both configurations read the same atomic ACL pointer on reload and serve through
the existing TCP and optional UDS listeners; no extra listener is needed.

`security.egress_allow_ranges` remains an explicit **global exemption for every
role and every port**, including permissive `fetch_url`. It takes precedence over
both the private-address block and the shared remote-range denial. Roles with a
hostname allowlist still require a matching host. `egress_allow_private_ranges`
does not override the remote-range denial. These address policies are built at
boot; changing remote ranges or global exemptions requires a restart.

## What the sandbox doesn't cover

### Interpreter-level execution within readable paths

Landlock's `AccessFSExecute` restricts which paths can be `execve`'d. It does
not restrict an allowed interpreter evaluating readable content: Python's
`exec(open(path).read())`, or bash reading a script, does not execute that
content's path through `execve`. Skills have read+exec on their handler
directory by construction. Any content the interpreter can read can become
code within that interpreter, including content on a mount without `x`.

### Network restrictions beyond Landlock

`landlock.V5.BestEffort().RestrictPaths(...)` uses only Landlock's filesystem
half. **Landlock restricts no egress here.** Adding `RestrictNet` would permit
TCP ports, not destination addresses: permitting the proxy's ephemeral
loopback port would permit that port on any host. An isolated skill instead
uses a UDS, leaving no proxy TCP connection for Landlock to restrict.

Landlock network rules do not cover UDP or raw sockets. Any future Landlock-net
work would still leave those outside its scope. The separate network namespace
and nftables policy can block non-loopback packets, including UDP; an explicit
DNS allowance is a packet-level exception, not a hostname ACL on DNS queries.
Non-isolated subprocesses can ignore `HTTP_PROXY` and connect directly. Loading
a skill without a `network` list remains allowed and does not imply it is offline.

### Best-effort degradation

Landlock installation uses `.BestEffort()`: older kernels enforce only the
filesystem rights their ABI supports. Without Landlock, the call silently
becomes a no-op and adds no filesystem restriction; the subprocess retains
the filesystem access available to its user and namespaces. Other requested
layers, such as seccomp, NoNewPrivs and network isolation, remain independent
and do not replace the missing filesystem policy.

`Probe()` reports host capabilities at boot, not which restrictions applied
to each invocation. There is currently no per-invocation enforcement report
or `[sandbox] require` switch. This best-effort behaviour does not extend to
a configured nftables filter failing installation: that error aborts execution.

### CPU and memory limits

`Policy.Validate` rejects negative `CPUQuota` and `MemoryLimitMB`, but applying
a policy does not create a cgroup, write `cpu.max` / `memory.max`, or attach
the subprocess. These values impose no CPU or memory limit. The cgroup v2
installer remains deliberately [deferred](../../DEFERRED.md#cgroup-v2-install-cpu--memory-limits).
Cancellation and `WaitDelay` do not substitute for CPU or memory quotas.

### Prompt injection / tool-call legitimacy

The sandbox controls what a tool **can do once it's running**. It does not judge whether the tool should have been invoked, or whether the arguments make sense for the user's actual intent. That's a **semantic** problem — the LLM read some untrusted content (a file, a web page, a message) and was steered into issuing a tool call the user didn't authorise.

Prompt injection defence lives in four other places in the stack, and they matter more than the sandbox for this class of attack:

| Mechanism | File / package | What it does |
|---|---|---|
| Turn exposure gate | `internal/compute/executor.go` | Connector-derived private data plus untrusted exposure requires approval before communicating or irreversible tools. Broad policy allows and session grants cannot answer this per-call gate. |
| Policy engine | `internal/policy/engine.go` | Rules keyed on `action` + `resource` + claims. `tool:exec` on a risky tool can be denied or `require_confirmation` outright, at the gate. |
| PreToolUse hooks | `internal/hooks/dispatcher.go` | Allow a hook to block a tool call based on arbitrary code — "is this invocation consistent with the current turn's intent?". |
| Registry constraints | `internal/compute/registry.go` | `allowed_paths`, argv templates, and param shapes constrain what a tool can even be **asked** to do. A `read_file` tool restricted to `/home/user/projects` gives injection a much smaller address space to target. |

### In-process builtins — and how `policy.d` reaches them anyway

Landlock and seccomp confine a **process**. The process running `read_file` is lobslaw: confining it would confine the agent loop, the Raft client and every provider connection along with the tool. So `sandbox.Apply` runs in `runSubprocess` and never in `runBuiltin`, and no amount of kernel enforcement will reach an in-process builtin.

That left the builtins deriving filesystem reach themselves, in four different ways — the mount resolver in some, a private `AllowedRoot` prefix test in the modality tools, `policy.CheckCommandPaths` in the shell, and nothing at all in others. An operator could confine `git` and not `read_file`, and after `policy.d` was wired to the registry the failure got quieter rather than louder: `policy.d/read_file.toml` would parse, load, log success, and be consulted by nothing.

`Policy.AllowsPath(path, Access)` closes that. It evaluates the **same struct** Landlock consumes, in Go, so the kernel check and the in-process check cannot disagree about what a policy said. `compute.guardPath` runs it as the last of five steps:

| # | step | who decides |
|---|---|---|
| 1 | **mount resolver** — is this inside a declared `[[storage.mounts]]`, in this mode (absoluteness falls out of it) | operator, at boot |
| 2 | **hardline floor** — `policy.CheckPath`: allow / confirm / deny | nobody; compiled in |
| 3 | **`policy.d/<tool>.toml`** — may *this tool* touch it | operator, hot-reloaded |

**`policy.d` may only subtract.** Steps 1–2 grant and refuse; step 3 narrows what step 1 already permitted and can never widen it.

There used to be a fourth step — an `internalExcludes` list in the fs builtins — sitting in front of the floor. It overlapped `protectedPaths` on `state.db`, `*.key` and `*.pem` while disagreeing about *why* (it called a key in somebody's home directory "cluster-internal"), missed everything the floor caught (`~/.ssh`, `~/.aws`, `/etc/shadow`, `.env`), and blocked `.git` wholesale because it was written for lobslaw's own data directory. Merged into the floor: `.raft`, `.snapshot` and `*.jwt` moved across, `.git` was dropped in favour of `.git-credentials`.

`*.pem` is the one pattern where the extension does not say what the file is. PEM is a container — a private key is PEM, and so is the certificate that key signed, which is the public half and is meant to be read. A name that unambiguously reads as a certificate (`ca.pem`, `fullchain.pem`, `node-cert.pem`) downgrades to **confirm**; anything mentioning `key`, `priv` or `secret` stays denied whatever else it says, and a name matching neither list stays denied too. The default is the floor, not the exception.

One asymmetry falls out of that and is deliberate: `CheckCommandPaths` refuses a *confirm* verdict outright, because a shell has nowhere to ask mid-command. So `ca.pem` becomes readable via `read_file` and stays refused inside a `shell_command`. Pinned by a test, so nobody later "fixes" it into a silent allow.

The merge also un-masks the floor's verdict model. The fs list was a flat deny that ran *first*, so on every shared pattern a `carveOut` could never take effect — latent rather than live, because none of the shared entries has one yet.

That direction is the safety argument, not a stylistic choice. `policy.d` is a set of hot-reloaded files under search paths that include one inside the operator's home — and the agent runs as that user. If a policy file could *grant* reach, an agent that talks somebody into running a shell would have a supported, documented, auto-reloading route to the memory key. Subtract-only means the worst a hostile policy file achieves is a broken tool: noisy, and recoverable.

The modality tools (`read_image`, `read_audio`, `read_pdf`) get one concession: their `AllowedRoot` satisfies step 1 in place of the mount resolver. Inbound attachments are written by the *channel* layer into that directory, and an operator who pointed `IncomingDir` somewhere that is not a declared mount had a working deployment before this chain existed — requiring a mount there would silently make every image, voice note and PDF unreadable. `AllowedRoot` replaces step 1 and nothing else; steps 2–5 still run, which is the point, because these tools previously had no internal-path check, no hardline and no policy at all.

The tools now on the shared chain: `read_file`, `write_file`, `edit_file`, `search_files`, `read_image`, `read_audio`, `read_pdf`, `remote_scp`. `list_files` and `glob` return names rather than content and keep the shorter chain. `shell_command` still uses `policy.CheckCommandPaths`, because it has a command string rather than a path.

---

In the security model, the sandbox is the **last line**: if policy, hooks, and registry constraints all let a bad invocation through, the sandbox ensures the *blast radius* is bounded by the tool's declared capabilities. It does not — and cannot — distinguish a legitimate `read_file /tmp/notes.md` from an injected one.

**Practical implication:** for tools with broad capabilities (anything that writes, executes, or sends data off the host), the right defence is `require_confirmation` in policy, not tighter sandboxing. A human-in-the-loop prompt is the only robust counter to "the LLM was tricked into doing something".

---

## Architecture: why a reexec helper?

Three of the above enforcement steps (**NoNewPrivs, Landlock, seccomp**) have the same constraint: **they must be installed in the target process, between `fork()` and `execve()`.** Applying them to the Go parent poisons the parent (the agent can no longer do anything the sandbox disallowed). Go's stdlib exposes no post-fork, pre-exec hook other than the limited set of `SysProcAttr` fields, and those don't include Landlock or seccomp.

The standard solution, used by runc / containerd / podman, is the **reexec helper pattern**:

```mermaid
sequenceDiagram
  autonumber
  participant Parent as lobslaw (agent)
  participant Fork as fork'd child
  participant Helper as sandbox-exec<br/>(same binary, hidden subcmd)
  participant Kernel as Linux kernel
  participant Target as target tool

  Parent->>Parent: sandbox.Apply rewrites cmd<br/>cmd.Path = /proc/self/exe<br/>argv = ["lobslaw", "sandbox-exec", "--", "/real/tool", "args..."]<br/>env += LOBSLAW_SANDBOX_POLICY=<b64>
  Parent->>Fork: clone(Cloneflags: CLONE_NEWUSER|NEWNS|NEWPID|...)
  Note over Fork,Kernel: UID/GID mappings written<br/>by parent before child resumes
  Fork->>Helper: execve(/proc/self/exe sandbox-exec ...)
  Helper->>Helper: Decode policy from env,<br/>unset LOBSLAW_SANDBOX_POLICY
  Helper->>Kernel: prctl(PR_SET_NO_NEW_PRIVS, 1)
  Helper->>Kernel: landlock_create_ruleset + add_rule + restrict_self
  opt network filtering requested
    Helper->>Kernel: installNetfilter: nftables rules in child netns
  end
  Helper->>Kernel: seccomp(SET_MODE_FILTER, TSYNC, &bpf)
  Helper->>Target: execve(/real/tool, args, env)
  Note over Target: Tool runs with supported,<br/>requested kernel enforcement
```

`lobslaw sandbox-exec` is a hidden subcommand of the main binary. `sandbox.Apply` rewrites any `exec.Cmd` whose Policy carries an enforcement field (NoNewPrivs, AllowedPaths, or Seccomp.Deny) to invoke `/proc/self/exe sandbox-exec --` followed by the original target path + argv. The child reads the serialised policy from `$LOBSLAW_SANDBOX_POLICY`, performs the requested installs, unsets the env var so the target doesn't inherit it, then `execve`'s the actual tool. No separate binary to ship.

**Namespaces stay separate:** `Apply` applies CLONE_NEW* via `SysProcAttr.Cloneflags` directly — the helper isn't involved. Policies that only ask for namespaces (e.g. for lightweight tests) don't pay reexec cost. The helper rewrite is gated by `needsReexec` — effectively "does the policy have an enforcement field set".

This exact technique is **also what the active Go proposal ([golang/go#68595](https://github.com/golang/go/issues/68595)) replicates** — it adds post-fork-pre-exec landlock + NoNewPrivs install directly to the runtime's `forkExec` path, so callers don't need a helper. Until that lands, we do it ourselves.

---

## Library choices

| Layer | Library | Why |
|---|---|---|
| Landlock ruleset build | `github.com/landlock-lsm/go-landlock` | Pure Go, ergonomic API, maintained by landlock authors |
| Seccomp BPF filter | `github.com/elastic/go-seccomp-bpf` | Pure Go, production-used by Elastic Beats, CGO=0 |
| NoNewPrivs install | `golang.org/x/sys/unix.Prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)` | Stdlib-adjacent; no dep |

All three compose: NoNewPrivs is a prerequisite for Landlock (kernel enforces this); Landlock + seccomp are independent.

Related decisions:
- `lobslaw-seccomp-library` → `elastic/go-seccomp-bpf` (2026-04-22)
- `lobslaw-filesystem-sandbox` → `landlock-lsm/go-landlock` (2026-04-22)
- `go-cgo` project policy → `CGO_ENABLED=0` unless there's no alternative

---

## Upstream tracking

We are actively watching two Go proposals and one CL. If either of the first two lands, we can migrate the corresponding layer out of our helper and into `SysProcAttr` fields with no caller-visible change.

### [#68595](https://github.com/golang/go/issues/68595) — `proposal: syscall: support process sandboxing using Landlock on Linux`

**State:** Open. In proposal review. Active as of 2026-04-16.

**Author:** Günther Noack (`gnoack`), a Landlock kernel maintainer.

**CL:** [go.dev/cl/745940](https://go-review.googlesource.com/c/go/+/745940) — ~40-line patch to `src/syscall/exec_linux.go`.

**Proposed API:**

```go
cmd.SysProcAttr = &syscall.SysProcAttr{
    UseLandlockRestrictSelf:       true,
    LandlockRestrictSelfRulesetFD: rulesetFD,
    LandlockRestrictSelfFlags:     flags,
}
```

**Payload:** Between `fork()` and `execve()`, the Go runtime will call:

```c
prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0);
landlock_restrict_self(ruleset_fd, flags);
```

**Impact on lobslaw:** When this lands (Go 1.27 or 1.28, probably), we can delete the landlock branch of the helper and the NoNewPrivs prctl call. The ruleset FD building via `landlock-lsm/go-landlock` stays. Our `sandbox.Policy` type stays the same; only `Apply` changes.

### [#3405](https://github.com/golang/go/issues/3405) — `syscall: support 'mode 2 seccomp' on Linux`

**State:** Open. Inactive. Last comment 2024, filed 2012.

**Impact on lobslaw:** Probably never lands. Seccomp install will remain the permanent reason for the helper binary even after #68595.

### No standalone NoNewPrivs proposal

NoNewPrivs is not getting its own `SysProcAttr.NoNewPrivs` field. It rides along with the Landlock proposal above because Landlock *requires* it. If #68595 lands, NoNewPrivs comes with it.

---

## What happens when stdlib lands

Migration path, when #68595 ships:

1. Upgrade `go.mod` to the minimum version containing the feature.
2. In `internal/sandbox/apply_linux.go`, **build the Landlock ruleset in the parent** (not the child) using the same go-landlock calls, but with an `AsRuleset()`-style modifier that returns the FD instead of calling `landlock_restrict_self`.
3. Pass the FD + flags via `cmd.SysProcAttr.LandlockRestrictSelfRulesetFD` and set `UseLandlockRestrictSelf = true`.
4. Drop the landlock + NoNewPrivs branches from the helper subcommand.
5. Keep the helper subcommand for seccomp only.

Caller-visible API of `sandbox.Policy` does not change.

---

## Policy attachment: where Policies live

A `sandbox.Policy` is a pure value type — no identity, no scope. Where it's attached is orthogonal:

| Attach point | Where | Purpose |
|---|---|---|
| `ExecutorConfig.Sandbox` | `internal/compute/executor.go` | Fleet-wide default — applied to any tool without a specific policy |
| `Registry.SetPolicy(name, *Policy)` | `internal/compute/registry.go` | Per-tool — the common case |
| `InvokeRequest.Sandbox` *(future)* | `internal/compute/executor.go` | Per-invocation override — deferred until a caller needs it |

`Executor.resolvePolicy` walks the chain: **tool-specific → fleet default → nil**. A nil Policy means "no sandbox" — `sandbox.Apply` is a no-op. A non-nil empty Policy (`&Policy{}`) short-circuits the chain, making it the way to say "this tool is explicitly unsandboxed even though the fleet sandboxes".

---

## Standard presets

Every preset is **read-only by default**. Operators compose explicit `path:rw` overrides for paths a tool needs to write to — least-privilege posture means the operator has to say "yes I really want this writable".

| Preset | Description | Paths |
|---|---|---|
| `system-libs` | OS executables + shared libraries (RX) | `/usr`, `/bin`, `/sbin`, `/lib`, `/lib64` |
| `system-certs` | TLS CA bundles for HTTPS (RO) | `/etc/ssl`, `/etc/ca-certificates`, `/etc/pki` |
| `dns` | DNS resolver + hosts file (RO) | `/etc/resolv.conf`, `/etc/nsswitch.conf`, `/etc/hosts` |
| `tmp` | `/tmp` scratch space (**RW**) | `/tmp` |
| `home-config` | User config dir (RO) | `~/.config` |
| `git-config` | Git config + global hooks (RO) | `~/.gitconfig`, `~/.config/git` |
| `ssh-keys` | SSH keys + known_hosts (RO) | `~/.ssh` |
| `gpg-keys` | GPG keyring (RO) | `~/.gnupg` |
| `aws-creds` | AWS credentials + config (RO) | `~/.aws` |

Defined in code (`internal/sandbox/preset.go` → `BuiltinPresets`). Operators extend/override via `.policy.toml` files in `policy.d/_presets/`.

### Path access notation: `path[:flags]`

| Suffix | Access | Landlock rule kind |
|---|---|---|
| *(none)* | read-only | `RODirs` / `ROFiles` |
| `:r` | read-only | `RODirs` / `ROFiles` |
| `:rw` | read + write | `RWDirs` / `RWFiles` |
| `:rx` | read + execute | `RODirs` (grants exec) |
| `:rwx` | full access | `RWDirs` (grants exec) |

Bare `w` or `x` without `r` is rejected — always a typo in practice.

### Composition semantics

Operating on the composed list of PathRules from all presets + inline paths:

1. **`~` expansion** happens at compose time via `os.UserHomeDir()` (the agent's UID's home — single-tenant model).
2. **Canonicalisation** via `filepath.EvalSymlinks`. Missing paths are silently dropped (matches landlock's `IgnoreIfMissing` posture).
3. **Longest-realpath wins** for nested paths — handled by landlock itself at kernel-level per-path rule evaluation. `/usr/local/app` overrides `/usr` for files inside it.
4. **Exact realpath duplicates** merge to the **most-permissive** access (RW beats R, RWX beats RW).

Resolved rules are returned sorted longest-path-first so debug logs and iteration read "most-specific first".

---

## The `.policy.toml` file format

Ship alongside skills or drop into a `policy.d/` directory. Filename convention: stem = tool name.

### Discovery model — multi-directory with layered precedence

**Policy directories are a list, not a single path.** The loader merges all of them with "later wins" semantics so operators can layer sources the way `git config` layers system/global/local.

**Default discovery** (when nothing is specified, in load order — earliest is lowest priority):

1. `$XDG_CONFIG_HOME/lobslaw/policy.d/` (or `~/.config/lobslaw/policy.d/`) — user-global
2. `<config-dir>/policy.d/` — derived from resolved `config.toml`
3. `<cwd>/policy.d/` — workspace-local

Duplicates are collapsed via `EvalSymlinks` (common in dev where `configDir == cwd`). Missing directories are skipped silently.

**Explicit lists skip the defaults entirely** — standard CLI ergonomics (*"if I set `--policy-dir`, don't sneak in extras"*). Three ways to set an explicit list, in precedence order:

| Source | How |
|---|---|
| **CLI (highest)** | `--policy-dir <path>` repeatable: `lobslaw --policy-dir /corp/defaults --policy-dir /srv/project/policy.d` |
| **Config** | `[sandbox] policy_dirs = ["/corp/defaults", "/srv/project/policy.d"]` — array of strings |
| **Env** | `LOBSLAW__SANDBOX__POLICY_DIRS=/corp/defaults,/srv/project/policy.d` |

Whichever is set at the highest-precedence layer wins and replaces the lower layers entirely. Within a single source, list order is load order; later dirs override earlier on same-tool conflicts.

```
<policy-dir>/
├── git.toml                 # applies to the "git" tool
├── rsync.toml
├── curl.toml
└── _presets/                # optional operator preset overrides
    ├── corp-certs.toml
    └── my-code.toml
```

Example: in a container at `/app/data` with user-config at `~/.config/lobslaw/policy.d/`, the default merge loads both; a site-wide `git.toml` in user-config can define baseline permissions, and a per-workspace `git.toml` in `/app/data/policy.d/` overrides specific entries.

### Shell subprocess policy

`shell_command` looks up its registry policy on every invocation, so the existing
operator policy loader and watcher also apply to the shell. Its policy is composed
with the storage mounts and compiled shell runtime paths. These filesystem grants
are additive: a narrower operator entry does not remove a broader runtime or storage
grant. The in-process `guardPath` subtraction described above is a separate mechanism.

Operator syscall denials supplement the default seccomp deny list. Namespace and
network-filter settings pass through to the existing sandbox helper. Unsupported CPU,
memory and command-deny controls, and network allow rules without network filtering,
fail the invocation instead of being silently ignored. The command approval gate and
compiled command/path checks still run first.

A non-nil `Policy.EnvWhitelist` replaces the shell's fixed `PATH`/`HOME` environment;
an explicitly empty list passes no parent variables. Without an operator policy or
storage mounts, the existing test/development fallback still runs without a sandbox.

### Tool policy schema

```toml
# <config-dir>/policy.d/git.toml
name = "git"                       # must match filename stem (if set)
description = "git operations with SSH/GPG/config access"

# Compose from presets (built-in or operator-defined)
presets = ["system-libs", "system-certs", "git-config", "ssh-keys", "dns"]

# Inline path entries; path[:flags] format. Flags default to "r".
paths = [
    "~/code:rw",
    "/tmp:rw",
]

no_new_privs = true                # strongly recommended
network_allow_cidr = ["0.0.0.0/0"] # enforcement deferred (nftables)

# Seccomp: either apply DefaultSeccompPolicy...
seccomp_default = true
# ...OR specify a custom deny list (mutually exclusive with above)
# seccomp_deny = ["ptrace", "mount", "init_module"]

[namespaces]
user = true
mount = true
pid = true
```

Path modes retain their execute bit through policy loading and preset composition:
`r` and `rw` do not grant execution; use `rx` or `rwx` where execution is needed.
The `system-libs` preset grants `rx` so executables and dynamic loaders remain usable.
Existing custom policies that relied on implicit execution from `r` must add `x`.

For executor subprocesses, `env_whitelist = ["PATH", "LANG"]` replaces the default
environment allowlist. Omit the field to inherit the executor default, or set
`env_whitelist = []` to pass no parent environment variables. This selects variable
names from the node's environment; it does not store their values in the policy file.
The subprocess itself may create variables such as `PWD`.

### Preset override / extension schema

```toml
# <config-dir>/policy.d/_presets/my-code.toml
name = "my-code"                   # must match filename stem
description = "My own source tree (RW)"
paths = [
    "/srv/code:rw",
    "~/personal-projects:rw",
]
```

Same-name override of a built-in is allowed; the loader logs it via `LoadResult.OverriddenBuiltins`.

### Load order + discovery

`sandbox.LoadPolicyDir(dir, opts)` (called at startup):

1. Load `_presets/*.toml` first → `RegisterPreset` each.
2. Load top-level `*.toml` → `PolicySpec.ToPolicy()` for each.

Ordering matters: tool policies in the same dir can reference presets defined in `_presets/`.

Missing `dir` is a no-op — callers can unconditionally point the loader at a path without feature-detecting whether it exists.

### Integrity check

Every `.policy.toml` file is verified before parsing. Failed files are logged at `WARN` and land in `LoadResult.Rejected`; siblings that pass continue to load (one bad file never poisons the whole directory).

| Check | Unix | Windows |
|---|---|---|
| **Owner UID** | Must match `LoadOptions.TrustedUID`. Default: `os.Geteuid()` — i.e., the agent's own UID. Set to `-1` to skip. | No-op (NTFS ACLs aren't inspected; protect the dir via filesystem permissions instead). |
| **Mode mask** | File must NOT have any bit in `LoadOptions.RejectWritableMask`. Default: `0o022` — rejects group-writable and world-writable. | No-op. |
| **Escape hatch** | `LoadOptions.SkipPermChecks = true` disables both checks (e.g. for k8s volume drivers that can't preserve Unix mode). | (Always-on — the check is already no-op on Windows.) |

Threat model: an attacker with write access to the policy directory at its own UID could otherwise drop a permissive policy on next hot-reload. The UID check defeats that ("only files I or someone with my privileges authored are trusted"). Same well-trodden pattern as OpenSSH's `~/.ssh/config` check and sudo's `/etc/sudoers` check.

### Hot-reload

Operator loads rebuild presets from built-ins on each reload, carrying overrides
across policy directories in order. Deleting an override restores the earlier
directory's definition, or the built-in when no earlier override remains.
A deleted custom preset makes dependent policies invalid; the existing rejected
policy handling applies. Operator reloads do not mutate skill preset registrations.

The `sandbox.Watcher` wraps `fsnotify` with a 250ms debounce. Start with a `*PolicySink` (satisfied by `compute.Registry`) and a `context.Context`:

```go
w := sandbox.NewWatcher(dir, registry, opts, 0) // 0 = default 250ms debounce
w.Start(ctx)  // initial load + fsnotify subscribe
// ... ctx cancellation stops the watcher
```

- Editor write-bursts (vim's write-swap-rename) coalesce into one reload.
- Deleted files clear the per-tool policy via `SetPolicy(name, nil)` — the fleet default takes over again.
- Rejected files (perm check fail) log at WARN but don't stop siblings.
- Only tools the watcher previously loaded are mutated; skill-set policies remain untouched.

Hot reload cannot currently be disabled. `[sandbox] hot_reload_opt_out`
used to be documented here as the way to get load-once-at-boot behaviour
for air-gapped deployments and `--read-only` containers — it was parsed,
and read by nothing, so it never disabled anything. The key has been
removed rather than left as an option that quietly does not exist.

### Skill-bundled policies

Skills ship a `policy.d/` subtree identical in shape to the operator's top-level one. The loader exposes `sandbox.LoadSkillPolicies(skillPolicyDir, ownedTools, sink, opts)` which wraps `LoadPolicyDir` with an **ownership guard**: a skill may only ship policies for tools it actually registers. Policies for tool names outside `ownedTools` are logged and rejected.

Boot-time ordering ensures precedence — operator's authoritative policies always win:

1. Skills install → `LoadSkillPolicies` per skill.
2. Operator policy.d/ loads → `LoadPolicyDir` + apply to Registry. Overwrites any same-name entries.
3. Hot-reload watcher subscribes to operator policy.d/ only (skills register their policies once at install, not continuously).

---

## Recipes

Minimal examples for common tools. All assume `no_new_privs = true` and `seccomp_default = true` are set.

### `git` (read/write repo, SSH/GPG auth, HTTPS push)

```toml
name = "git"
presets = ["system-libs", "system-certs", "dns", "git-config", "ssh-keys", "gpg-keys"]
paths = ["~/code:rw", "/tmp:rw"]
network_allow_cidr = ["0.0.0.0/0"]

[namespaces]
user = true
mount = true
```

### `rsync` (backup to a mount)

```toml
name = "rsync"
presets = ["system-libs", "system-certs", "dns"]
paths = ["~/code:r", "/mnt/backup:rw", "/tmp:rw"]
network_allow_cidr = ["10.0.0.0/8"]
```

### `curl` (fetch public URLs, no file writes)

```toml
name = "curl"
presets = ["system-libs", "system-certs", "dns"]
paths = ["/tmp:rw"]
network_allow_cidr = ["0.0.0.0/0"]
```

### Owner-authored `bash` (unsandboxed — "I trust this")

```toml
name = "bash"
# No presets, no paths, no enforcement fields → short-circuits the
# fleet default and runs fully unsandboxed. Explicit override means
# the operator owns the decision.
```

### Untrusted `run_python` skill (tight bounds)

```toml
name = "run_python"
presets = ["system-libs"]
paths = ["/var/lobslaw/workspace:rw", "/tmp:rw"]
no_new_privs = true
seccomp_default = true

[namespaces]
user = true
mount = true
pid = true
network = true   # isolate — run_python gets no egress
```

---

## Why this deserves its own document

It isn't obvious from reading `internal/sandbox/` alone why we:

- Have a `sandbox-exec` subcommand wiring helper code into `cmd/lobslaw/`.
- Serialise `Policy` to JSON across the exec boundary when we already have the struct in-process.
- Write a helper at all when stdlib has `SysProcAttr`.

This file is the why. If #68595 or #3405 moves, update the Upstream Tracking section. If the helper pattern ever feels vestigial, check whether the proposals landed before deleting it.
