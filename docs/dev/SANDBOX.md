# Sandbox

How `internal/sandbox` isolates tool subprocesses from the host, and why the
architecture looks the way it does.

## TL;DR

A sandboxed tool runs with **layered defences**, each a separate kernel mechanism:

1. **User + PID + mount + (optionally) network namespace** — cheap isolation via `syscall.SysProcAttr.Cloneflags`. Wired.
2. **Path canonicalisation + containment** (`CanonicalizeAndContain`) — no symlink-out, no `..` traversal, no hardlink escape (`RequireSingleLink`). Wired.
3. **Policy validation** — `Policy.Validate` rejects relative paths, read-only-outside-allowed, negative quotas. Wired.
4. **`NoNewPrivs` + Landlock filesystem LSM (with signal and abstract-socket scopes) + capability drop + seccomp BPF deny-list**: layered enforcement via the `lobslaw sandbox-exec` reexec helper. **Wired.**
5. **cgroup v2 CPU/memory limits** — deferred; `WaitDelay` already bounds wall-clock.
6. **nftables egress control**: wired for skills and stdio MCP servers declaring `network_isolation`; drops non-loopback traffic inside the subprocess's own network namespace. A loopback relay carries the isolated tool's proxy traffic to the egress socket.
7. **An enforcement report**: the helper records which of the above actually applied, and `[sandbox] require` turns "could not apply" into a refusal.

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
| 2 | Visible paths | [Private root](#private-root) in a mount namespace | Only granted paths exist; needs a user namespace, so `shell_command` has none |
| 3 | Readable / writable paths | Landlock `RestrictPaths`, per-mount bits | `mountModeAccessFS` preserves r/w/x, so `rx` cannot grant write |
| 4 | Executable paths | Landlock `AccessFSExecute` | Controls `execve` by path; interpreter evaluation is outside this model |
| 5 | Egress from isolated skills and MCP servers | Network namespace + nftables drop-all-but-loopback, plus the [proxy relay](#the-proxy-relay) | The relay listens on loopback inside the namespace and forwards to the egress Unix-domain socket (UDS); no direct route out under the default policy |
| 6 | Egress from non-isolated subprocesses | `HTTP_PROXY` / `HTTPS_PROXY` environment → smokescreen | Advisory: a subprocess can ignore the variables |
| 7 | Allowed hostnames | Smokescreen ACL for `skill/<name>` or `mcp/<name>` | Requires traffic to pass through the proxy |
| 8 | Capabilities in the user namespace | [Capability drop](#capability-drop) | A tool that is uid 0 in its user namespace holds and regains nothing across `execve` |
| 9 | Signals and abstract-socket connects | Landlock scopes (ABI 6, kernel 6.12 or later) | The tool can reach only processes and abstract sockets in its own Landlock domain |
| 10 | Syscalls | Seccomp BPF deny-list, plus [no new namespaces](#seccomp-and-nested-namespaces) | Denied calls return `-EPERM`, not `SIGSYS`; `clone3` returns `-ENOSYS` |

**Install ordering is load-bearing:** NoNewPrivs → (in a network namespace:
loopback up, relay started) → private root → Landlock → nftables → capability
drop → seccomp → `execve`. NoNewPrivs is required for Landlock. The relay is
started before Landlock because it is a re-exec of this binary, which the tool's
Landlock policy would not let it execute; it confines itself. It also starts
before the private root, so it keeps the host's tree and its egress socket.
Landlock follows the private root, so its rules name paths in the new tree. Landlock comes before
nftables so its filesystem policy also covers the `nft` binary. nftables comes
before the capability drop because `nft` needs `CAP_NET_ADMIN`, and the drop
comes before seccomp so no deny-list can block it. Seccomp is last so a
tightened deny-list cannot block Landlock's own syscalls or filter setup.
The network rules run only inside the subprocess's network namespace, never
the host namespace containing lobslaw and smokescreen.

In-process lobslaw HTTP clients use `egress.For(role)`: the proxy is their
transport, rather than an optional environment setting. The `forbidigo` lint
rule blocks direct HTTP client construction outside `internal/egress`. That
path is enforced and is separate from subprocesses that can ignore a proxy.
A skill manifest with non-empty `network` must set top-level
`network_isolation: true`; parsing refuses an advisory allowlist otherwise.
Isolation reaches the proxy through the configured UDS, by way of the
[proxy relay](#the-proxy-relay): the tool's HTTP library sees an ordinary
`http://` proxy on loopback, so it needs no `unix://` support. A library that
ignores `HTTP(S)_PROXY` has no network under isolation, which is the safe
failure.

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

## The enforcement report

Which layers a tool was *asked* to run under and which actually applied can
differ: Landlock is best-effort, a helper without `CAP_SETPCAP` cannot drop the
bounding set, a kernel without ABI 6 has no scopes. The helper therefore
records what took effect, reading it back from the kernel where it can, and the
parent carries that record to every place an operator looks.

```go
type EnforcementReport struct {
    Sandboxed      bool   // false: no policy, so no sandbox ("none")
    LandlockABI    int    // 0 = none applied; min(5, kernel ABI)
    LandlockRules  int
    LandlockScoped bool   // signal and abstract-socket scopes (ABI 6)
    NetNS, NetFilter, Relay bool
    SeccompRules   int
    NoNewPrivs     bool   // read back from the kernel, not assumed
    CapsDropped    bool   // read back from the kernel
    CgroupLimits   string // "requested-not-applied" while cgroups are deferred
    Refused        string // [sandbox] require: the mechanism that would not apply
    Error          string
}
```

`LandlockABI` is `min(5, kernel ABI)`: the helper asks for ABI 5's filesystem
rights and go-landlock's best-effort mode downgrades to what the kernel has, so
the figure is computed from the kernel's ABI rather than read back from the
ruleset. The scopes are reported separately in `LandlockScoped`.

**How it travels.** `sandbox.Apply` returns a `*Confinement`. It creates a pipe,
passes the write end to the helper as an extra file, and names the descriptor
in `LOBSLAW_SANDBOX_REPORT_FD`. The helper writes one JSON value, closes the
descriptor and unsets the variable before `execve`, so the target never holds
the channel and cannot forge a report. The caller calls `Confinement.Report()`
after the command runs, on every path; it reads at most 4 KiB and rejects
unknown fields, because the bytes come from a process the parent is confining.
The parent fills in `Missing` itself, comparing the report with the policy it
applied. A policy that asks only for namespaces has no helper: the parent
reports it directly (`Sandboxed` true, `NetNS` as requested). A tool with no
policy reports `none`. `execretry` rebuilds the pipe on each retry, so a
retried command still reports.

**Where it shows up.**

| Where | Form |
|---|---|
| `tool_call` trace span, `confinement` field | One string, see below |
| OTLP export | attribute `lobslaw.confinement` |
| `lobslaw trace <turn>` | the `CONFINEMENT` column |
| `mcp_list` | `confinement` per stdio server, taken once at spawn |
| Boot and degraded WARNs | mechanism names only |

The string is mechanism names and counts, never paths, arguments, output or
error text: `no_new_privs landlock:v5/12+signal,abstract_unix netns netfilter
relay caps_dropped seccomp:31`. `none` means no sandbox, `namespaces-only` means
the parent vouched for clone flags and nothing else, `install-error` means the
helper failed, and `missing:<mechanisms>` lists what the policy asked for and
did not get. In-process builtins are not subprocesses and have no field.

**WARN on degradation.** When the report shows less than the policy asked for,
the node logs `sandbox: tool ran with less confinement than its policy asks for`
with the tool and mechanism. It logs once per tool and mechanism per process
lifetime (`OnceWarner`), not per call: on a kernel without Landlock a per-call
line would flood the log. The tool name for a stdio MCP server is its egress
role, `mcp/<name>`.

Tool-call auditing is a separate matter. No audit entry is written per tool
call; the trace span is the only per-call record, and tracing is off by
default.

### Boot check

At boot the node runs `Probe()` once and compares it with the policies it will
apply: operator `policy.d` policies, the fixed shape skills and `shell_command`
use, and each configured MCP server. For every mechanism some policy uses and
the host lacks (Landlock, seccomp, user namespaces, network namespaces,
NoNewPrivs) it logs `sandbox: this host lacks mechanisms that tool policies
use; those tools run without them or fail to start`. Landlock degrades to
nothing without a word, so start-up is the one place an operator hears about it.
The user-namespace probe reads the kernel sysctls only, so it cannot see an
AppArmor `restrict_unprivileged_userns` rule or a container seccomp profile
that blocks `clone(CLONE_NEWUSER)`; there the failure shows at spawn.

## `[sandbox] require`

```toml
[sandbox]
require = ["landlock", "seccomp", "no_new_privs"]
```

Off by default, because best-effort is the right default for a personal
single-node install. When set, degrading to less becomes a refusal, node-wide.
Names: `landlock`, `landlock_scopes` (ABI 6, Linux 6.12), `seccomp`, `no_new_privs`, `netns`, `user_namespaces`, `private_root`. An
unknown name fails config load, since a misspelt requirement would otherwise
require nothing.

The reading is strict: **every sandboxed subprocess must get each required
mechanism.** That has three consequences.

1. A tool whose policy does not ask for a required mechanism, and a tool with
   no policy at all, is refused in the parent before anything is spawned
   (`sandbox.RefusedError`). `sandbox.SetRequired` is read by `Apply`, so
   policies loaded or hot-reloaded after boot are held to it too.
2. A tool whose policy asks for it, on a kernel that cannot apply it, is
   refused by the helper. After installing, the helper checks the report; if a
   required mechanism is missing it writes the report with `Refused` set and
   exits 126 **without calling `execve`**, so the target never runs. The parent
   decides refusal from the report, never from the exit status, because a
   target can exit 126 too.
3. `user_namespaces` is a clone flag, so it is vouched for by `Start`
   succeeding; there is no report field for it.

The error names the mechanism: `landlock is required but would not apply;
command refused`. On a platform with no sandbox (non-Linux) any requirement is
unmet and the command is refused.

At boot, `Probe()` is checked against the list and the node refuses to start
when the host lacks a required mechanism (`sandbox: [sandbox] require names
... which this host cannot apply`), so the failure is early and obvious rather
than a refusal on the first tool call.

There is no `require` name for capability dropping or the relay, and
`netfilter` is not a name either: it is a configured filter whose failure
already aborts execution.

## Private root

A tool in its own user namespace whose policy grants paths gets a root
holding only those paths (`internal/sandbox/root_linux.go`). Landlock already
stops it reading or writing anything else, but not `stat`, `readlink` or
`connect` to a Unix socket at a path, so without this a tool could list the
host's tree and reach sockets under `/run`. The helper, on its locked thread:

1. unshares a mount namespace and makes every mount private;
2. opens each granted path, following symlinks (a missing one is skipped, as
   Landlock's `IgnoreIfMissing` does);
3. mounts a tmpfs, binds each grant at its own path, then narrows the bind:
   read-only unless granted write, `noexec` unless granted exec, `nosuid`
   always, on every submount (`mount_setattr`, Linux 5.12; earlier kernels
   narrow the top mount only). Never `nodev`, since `/dev/null` is a grant. A
   grant of `/tmp`, where the root is assembled, is bound without its
   submounts, since a recursive bind would carry the root's own tmpfs;
4. recreates the host's symlinks in the directories it made, where they lead
   into the root: `/lib` on a merged-`/usr` host, which every binary names its
   loader through, or `/etc/resolv.conf` under systemd-resolved. Preset paths
   are canonical, so without these the names tools use would be missing;
5. `pivot_root`s into the tmpfs, detaches the old root, makes `/` read-only
   and returns to the working directory if it is in the root, else `/`.

`/proc` is absent unless granted, as it is unreadable under Landlock anyway. A
tool that reads `/proc/self/exe` or `/proc/cpuinfo` gets `ENOENT` rather than
`EACCES`.

A grant of `/dev/shm`, which the `devices` preset gives, is not the host's: the
root gets a fresh tmpfs there, sticky and world-writable as the host's is,
narrowed to the grant. `shm_open` names are global within a `/dev/shm`, so with
the host's a tool would share them with every other tool, the node and a
sandboxed daemon such as signal-cli. Only a grant of `/dev/shm` on its own gets
one. A policy that also grants a path inside `/dev/shm` names a host object the
tool is meant to share, and one that grants all of `/dev` names the host's
devices: either way the host's `/dev/shm` is bound as it is, so no granted path
is hidden under a fresh tmpfs. `shell_command`, with no user
namespace and so no private root, still shares the host's `/dev/shm`, as do the
node and any other unsandboxed process.

The boot check does not take the user-namespace sysctls as proof: it builds a
private root in a disposable child (`sandbox.PrivateRootWorks`, the hidden
`sandbox-root-probe` subcommand), since a container's seccomp profile or an LSM
can refuse the mount setup they allow. `debug_sandbox` shows the result as
`private_root_supported`.

A kernel that refuses the mount namespace leaves the tool on Landlock alone and
the report shows `private_root` missing; any failure after the namespace exists
fails the command. A policy with no paths, or one granting `/`, gets none.
`shell_command` runs without a user namespace, so it keeps the host's tree.

## Protected paths

A component that keeps secrets or code on disk registers them with
`sandbox.Protect` while it runs (`internal/sandbox/protected.go`). Each
protection names paths no other policy may grant at all, and paths no other
policy may grant write to. The Signal channel protects its data directory,
which holds the linked device's identity keys, from any grant. From write
grants it protects everything signal-cli executes from: its executable and
install root, its Java, the system's executables and libraries, and wherever a
link in its `lib` directory or its Java leads (a JDK links its configuration
out to `/etc`). Only those trees are walked, not the install root, which for a
launcher installed straight into a shared prefix such as `/usr/local` is the
whole prefix. A directory in them that lobslaw's user cannot search is
skipped, since signal-cli runs as the same user and can reach nothing under it.
One it can search but not list is refused: signal-cli could still open what is
in it by name, and its links cannot be checked. The trees themselves must be
readable, or the channel does not start; the launcher need only be executable.
A tool able to write any of them could put its own code in signal-cli's place.
The executable and the Java are resolved once, every link followed, and those
resolved paths are both what is protected and what runs: `JAVA_HOME` is passed
resolved, and taken from the `java` on `PATH` when unset, so a link a tool
repoints later changes nothing.

`Apply` checks every policy before anything is spawned, so the rule holds for
every spawner and every source of grants: presets, `policy.d` and its hot
reloads, storage mounts, an MCP server's command and launcher directories, and
skills. The `policy.d` loader also rejects a file that grants a protected path,
with the reason, so the operator hears of it once rather than at every call.
Grants and protected paths are compared resolved, in both directions: a grant
of a parent covers the protected path, and a grant inside it is part of it. A
grant that does not exist yet is resolved through its deepest existing
ancestor. Only the holder's own policy (`Policy.Holder`, never serialised)
may grant what it registered.

The in-process fs builtins do not spawn, so the hardline floor protects the
same data directory for them (`policy.ProtectDir`).

## Capability drop

A tool in a user namespace is uid 0 there, and root keeps its capabilities
across `execve`. Without more, the target would hold `CAP_NET_ADMIN` and
`CAP_SYS_ADMIN` over its own namespaces; seccomp blocks `mount` and `unshare`
but not netlink, so an isolated tool could rewrite its own nftables rules.

After nftables and before seccomp the helper empties every set
(`dropCapabilities`, `internal/sandbox/caps_linux.go`):

- sets `SECBIT_NOROOT`, `SECBIT_NO_SETUID_FIXUP` and their `_LOCKED` bits, so uid 0
  regains nothing on `execve`;
- drops each capability from the bounding set, found by walking
  `PR_CAPBSET_READ`;
- clears the ambient set;
- `capset`s effective, permitted and inheritable to empty.

It then reads the sets back with `capget` and reports `caps_dropped` from
that. The read-back uses `capget` and `prctl` on the thread that will `execve`
rather than `/proc`, because capabilities are per-thread and Landlock may block
`/proc`.

Limits:

- A helper without `CAP_SETPCAP` (for example `shell_command` on a non-root
  node, which has no user namespace) skips the bounding-set and securebits
  steps. NoNewPrivs still stops `execve` granting anything, and the report
  leaves `caps_dropped` false.
- A policy that asks only for namespaces has no helper, so no drop: its target
  keeps uid 0's capabilities inside the namespace.
- A uid-0 tool loses `CAP_DAC_OVERRIDE` and the rest. The one npx server checked
  by hand (server-memory 2.2.3) was unaffected; a tool that relied on root's
  file-permission bypass inside its namespace would not be.

## Seccomp and nested namespaces

A new user namespace gives its first process a full capability set, and the
capability drop does not carry into it. A tool that could create one would
regain `CAP_NET_ADMIN` and `CAP_SYS_ADMIN` over fresh namespaces, and with them
the nf_tables and netlink kernel surface. `unshare` is on the deny-list, but
`clone` can create the same namespaces, so whenever a seccomp filter installs
(`installSeccomp`, `internal/sandbox/install_linux.go`) it also:

- refuses `clone` with `-EPERM` when its flags carry any `CLONE_NEW*` bit
  (`NEWUSER`, `NEWNS`, `NEWPID`, `NEWNET`, `NEWUTS`, `NEWIPC`, `NEWCGROUP`,
  `NEWTIME`). The flags are argument 0 on both amd64 and arm64;
- answers `clone3` with `-ENOSYS`. Its flags sit in a struct the filter cannot
  read, so it is refused whole and libc and Go fall back to `clone`, as Docker's
  and Chrome's profiles do.

Namespaces are made by the parent's `SysProcAttr` before the helper installs
the filter, so the target's own namespaces are unaffected. Threads, `fork` and
`os/exec` use `clone` without `CLONE_NEW*` and keep working. The two rules are
counted in the report's `seccomp:N`.

A tool that needs namespaces after it starts cannot have them. That includes a
skill or MCP server that runs lobslaw itself, bubblewrap, `podman` and
`unshare`-based tools: their nested `clone` fails with `EPERM`.

## The proxy relay

A network namespace has no route out, and most non-Go HTTP libraries cannot use
a `unix://` proxy URL, so a Python or Node tool in a namespace could not reach
the egress proxy at all. The relay lets any runtime that honours `HTTPS_PROXY`
do so.

When a policy has `Namespaces.Network` and the environment's proxy variable is
the `unix://<path>?role=<role>&secret=<secret>` form the parent issues
(`SubprocessUDSProxyURL`), the helper:

1. brings `lo` up in the new namespace, which starts down;
2. starts `lobslaw sandbox-relay <socket>` (a hidden subcommand beside
   `sandbox-exec`, dispatched from `internal/sandbox/helper.go`), which binds
   `127.0.0.1:<ephemeral>` and reports the port on stdout;
3. rewrites `HTTPS_PROXY`, `HTTP_PROXY` and their lowercase forms to
   `http://<role>:<secret>@127.0.0.1:<port>` through the single
   `egress.SubprocessProxyEnv` helper, and sets `NODE_USE_ENV_PROXY=1`.

The relay is a **pure byte pipe** (except in [JVM mode](#jvm-mode), below). Each accepted loopback connection is copied
in both directions to a fresh connection to the egress socket, with half-close
passed on. It parses no HTTP and adds or changes no headers: the target sends
`Proxy-Authorization: Basic role:secret` itself, and smokescreen checks it. The
target therefore keeps its own role credentials in its environment. The secret
authenticates that role and no other, so a target that rewrites the user name to
another role is refused by the proxy (407); it gains nothing it could not already
do as itself.

### JVM mode

A JVM reads no proxy variables, and Java's HTTP stacks cannot send proxy
credentials from configuration alone. signal-cli is the case in point: its
OkHttp clients and libsignal's Rust connections both take the proxy from the
JVM's default `ProxySelector`, with no username or password. A parent that
spawns a JVM adds `jvm=1` to the egress socket URL (`sandbox.RelayJVMParam`),
and then:

1. the helper drops every proxy variable from the target's environment, so the
   role's secret never reaches the JVM, and appends
   `-Dhttps.proxyHost=127.0.0.1 -Dhttps.proxyPort=<port>` (and the `http.`
   pair) to `JAVA_TOOL_OPTIONS`, after anything the parent set;
2. the relay is started with the role's `Proxy-Authorization` value in its
   environment, never its argv;
3. for each connection the relay reads the first request head, up to 8 KiB and
   30 seconds. A `CONNECT` with no `Proxy-Authorization` gets the role's added;
   every other head, including a `CONNECT` that carries credentials of its own,
   is forwarded unchanged. From there the connection is the same byte pipe.

This grants the target nothing it was not issued: the credentials are its own
role's, the relay listens only inside the target's network namespace, so no
other process can reach it, and smokescreen still checks the credentials and
the role's host list. The relay unsets its copy at start, but that does not
clear `/proc/<pid>/environ`, which the node's uid can read. Without `jvm=1` the
relay parses nothing, as before.

The relay confines itself before serving: NoNewPrivs, every capability dropped
on every thread, Landlock with no rules (no filesystem, no TCP bind or connect,
no outgoing signals or abstract sockets) and the default seccomp deny-list.
Connecting to a pathname socket is not a Landlock filesystem right, so it still
reaches the egress socket. It exits when its parent, the tool, exits: a pidfd
watch on the parent, plus `Pdeathsig`. `Pdeathsig` alone is not enough, because
the tool's Landlock signal scope can keep it from reaching the relay, which sits
in a domain of its own. A relay that does not report a port within five seconds
fails the tool.

What this does not give you:

- A library that ignores proxy variables has no network under isolation. That is
  the correct failure. Node's built-in `fetch` honours the variables only with
  `NODE_USE_ENV_PROXY`, which Node 24 and later read; older Node loses the network.
- A network namespace with no egress socket configured gets no proxy variable
  and no route out; operators who want isolation must set
  `security.egress_uds_path`.
- The relay needs a `CGO_ENABLED=0` build, as released. A cgo build refuses
  isolated tools, because libpsx misreads `/proc` inside a PID namespace when
  dropping capabilities on every thread.
- The relay is a child of the tool. A target that is itself an init-like
  reaper of every child would wait on it.

## Landlock scopes

From Landlock ABI 6 (kernel 6.12) the helper's Landlock domain also handles two
scopes: **signals** and **abstract unix sockets**. A tool can signal only
processes in its own domain, and connect only to abstract sockets created in it.
Without this, a stdio MCP server that had to fall back to the host namespaces
(see below) could signal lobslaw and every other process of the same user.

- The scopes join the filesystem ruleset rather than stack as a second domain,
  because every Landlock domain denies cross-directory links and renames unless a
  rule grants `refer`, which would undo the write mounts' grant.
- A policy with no paths still gets a domain for the scopes when it sets
  NoNewPrivs and the kernel is at ABI 6 or later: it handles only `refer` and
  the scopes, and grants `refer` beneath `/`.
- No domain handles TCP. Network behaviour is the namespace's and nftables'
  job, unchanged.
- Below ABI 6 the scopes are skipped and `landlock_scoped` is false in the report.
  The skip was exercised with an ABI-cap test hook, not on a real older kernel.
- The scopes are a reported mechanism, `landlock_scopes`. A policy requests them
  whenever it sets NoNewPrivs, and the report applies them when `landlock_scoped`
  is true, so a kernel below ABI 6 gives every such tool `missing:landlock_scopes`
  in its report, the once-per-tool degraded WARN, and a boot WARN. It is a
  `[sandbox] require` name, and the boot check refuses a host below ABI 6 for it.

Behaviour that changes for tools on a kernel with ABI 6:

- **`shell_command` cannot signal processes started by an earlier call.** Each
  call is its own domain, so a background process from one call is out of reach
  of the next.
- **Host abstract sockets are unreachable.** X11 on its abstract socket and some
  D-Bus setups no longer work from inside a sandboxed tool. Filesystem-path
  sockets are unaffected.
- **Policies with no paths gain the ptrace restriction** that any Landlock
  domain carries, because they now have a domain.

## Stdio MCP servers

A stdio MCP server is a subprocess that lives longer than one call, and until
this work it ran with no sandbox: the only control was the proxy environment
variables. It now goes through the same `sandbox.Apply` as skills and
`shell_command`, on first start and on every restart, because both pass through
the loader's `spawnStdio` path. The policy comes from `sandbox.SubprocessPolicy`
(shared with skills) and `internal/mcp/sandbox.go`.

**Default policy (every stdio server, Linux):**

| Layer | Setting |
|---|---|
| Presets | `system-libs`, `system-certs`, `dns`, `tmp`, `devices` |
| Execute | the directory of the resolved command, read and execute |
| Launcher cache | read, write, execute: the server's **own** directory `<data_dir>/mcp-cache/<server>/`, and nothing shared. npx and npm get `npm_config_cache`; bunx and bun get `BUN_INSTALL_CACHE_DIR`; uvx and uv get `UV_CACHE_DIR`, `UV_TOOL_DIR`, `UV_TOOL_BIN_DIR` and `UV_PYTHON_INSTALL_DIR`, each pointing under that directory. Created if missing, because a missing path gets no Landlock rule. A server started another way gets no cache. A node with no `data_dir` cannot start a launcher server. The variable names come from the launchers' docs and were not exercised against the real npm, bun or uv here |
| Host runtime | read and execute only: `~/.bun/bin` (bunx, bun). The command's own directory is read and execute as above, so the host's `uv`, `node` and `npx` are never writable either |
| NoNewPrivs, seccomp | on, with the default deny-list |
| Capabilities | dropped, when the helper can |
| Namespaces | user, PID, IPC and UTS, wherever the host allows user namespaces; the node's own only where it refuses them (below) |
| Environment | `PATH`, `HOME`, the server's own `env` and `secret_env`, and the proxy variables. Never the rest of the node's environment |

User, PID and IPC namespaces are what keep a server from signalling lobslaw and
every other process of its user on a kernel below Landlock ABI 6, which has no
[signal scope](#landlock-scopes): its own PID namespace does not contain them.
Some hosts block user namespaces (Ubuntu 24.04's AppArmor default, Docker's
default seccomp, the Debian sysctl), so the spawn is retried without them
(`SubprocessPolicy.HostNamespaces`) when it fails with EPERM or EACCES, or when
`Probe()` already says they are off. That fallback is logged once per server at
WARN, and applies to the `install` step too. A server in the node's namespaces
is protected from signalling only by the scopes, so on such a host below ABI 6
nothing is. `[sandbox] require = ["user_namespaces"]` refuses the fallback
instead: the retried policy does not ask for them, so `Apply` refuses it. A
`network_isolation` server always has its namespaces and never falls back. Any
other start failure, ENOSPC from an exhausted `max_user_namespaces` included, is
the server's failure and is not retried.

**`network_isolation = true`** (per server, `[mcp.servers.<name>]` or the
manifest) adds user, PID, IPC, UTS and network namespaces, nftables and the
[relay](#the-proxy-relay). The server must honour `HTTPS_PROXY` and the node
needs `security.egress_uds_path`. It is opt-in because a server that cannot use
a proxy would otherwise break. It is refused for a remote server.

**Advisory `networks`.** A stdio server with `networks` and no
`network_isolation` loads with a WARN naming the gap, and `mcp_list` shows
`network_acl: advisory` (`enforced` for an isolated one). It is not refused,
because that would break configurations that work today.

**Operator policy.** `<policy-dir>/mcp/<name>.toml` extends the default through
`Policy.Extend`: grants, namespaces and network rules add, syscall denials
supplement the baseline, and controls the helper cannot apply (CPU, memory,
command deny) fail the start rather than being ignored. It is loaded with the
same owner and mode checks as every policy file, and read at each spawn; there
is no watcher, so an edit applies at the server's next start. An `env_whitelist`
there replaces the default `PATH`/`HOME` selection. MCP names cannot contain `.`
or `/`, so `<name>.toml` is a safe file name.

**Environment.** `cmd.Env` is always set explicitly. It used to fall back to
inheriting the whole node environment, secrets included, when a server had
neither proxy nor `env`.

**The `install` command** runs before the server on every start, under the
server's own policy, cache directory and cleaned environment, so it is confined
exactly as the server is. Only `network_isolation` is dropped for it: it fetches
from a package registry, which is not among the hosts the server itself may
reach, and it still goes through the same egress proxy role as before. On a
node whose `[sandbox] require` lists `netns`, an isolated server's install
keeps its isolation instead, so the requirement holds and the registry's host
must be in the server's `networks`. A server
can write its cache, so an install step that ran outside a sandbox would run
code the server chose. The consequence is that an install that writes outside
the server's cache needs a grant in `policy.d/mcp/<name>.toml`, and a
`uv tool install` shim lands in the server's `UV_TOOL_BIN_DIR`, which is not on
`PATH`: start the tool through `uvx`. Pin the version in `install`; it is still
the supply-chain boundary.

**Reporting.** The report is taken once at spawn and stored with the server. It
is returned on every invocation result, so MCP tool spans carry it, and shown in
`mcp_list`. A refusal or install error fails the start.

**Elsewhere.** Off Linux there is no sandbox. A server that asks for
`network_isolation` fails to start. A server that does not starts unconfined with
a one-time WARN (`sandbox_mode = none`, matching `debug_sandbox`).

**Not covered by this sandbox:**

- Without `network_isolation` a server can dial any host directly.
- On a host that refuses user namespaces it runs in lobslaw's own, with no [private root](#private-root), so it sees the host's tree and its pathname Unix sockets. An isolated server fails to start there instead.

### Tool-definition pinning

A server's tool text reaches the model, so a definition that changes after the
operator saw it is a path for injecting instructions (a "rug pull"). The loader
keeps, per server, the sha256 of each tool's canonical JSON (RFC 8785)
over its name, description and input schema (`internal/mcp/pin.go`). Key order
and whitespace in the schema are not a change.

- At a server's first start, whatever it lists becomes the approved set.
- When the server's session is rebuilt, an unchanged tool registers, and a
  changed or new tool is **withheld**: not registered, a WARN naming the server,
  tool and digest, and listed in `mcp_list` under `pending_reapproval` by name,
  change (`changed` or `new`) and digest, never by text.
- A tool whose schema cannot be canonicalised is withheld, even at first start.
- `mcp_approve` (server, tool, sha256) registers a withheld tool and replaces its
  pin. It asks the operator through `ConfirmExactOperation` under action
  `mcp:approve-tool` and resource `<server>.<tool> <sha256>`, the same path a
  remote `mcp_add` uses, and the digest must match the one pending, so an approval
  covers exactly what was held. The confirmation summary carries the text: the
  new description and input schema, and for a changed tool the approved ones
  beside them. Each is quoted onto one line, so server text cannot start a line
  that reads as the prompt's own wording, marked untrusted with `untrustedText`,
  and capped at 2 KiB with a truncation marker. The loader keeps the approved text
  (capped the same way) next to each digest for this; the withheld text still
  never appears in `mcp_list` or the log. Showing it does not loosen the binding:
  the resource and the handler's check stay on the digest.

Limits: pins are in memory, so a node restart approves whatever the server lists
afresh. Only a rebuilt session is compared, and the loader rebuilds a session
only after `ErrSessionGone`, which only a remote (SSE) server returns. A stdio
server is not rebuilt in place, so for it the pin is recorded but nothing yet
compares against it. `list_changed` notifications are ignored. The text the operator is shown is capped, so a
change past the first 2 KiB of a description or schema is not visible in the prompt; the digest still covers all
of it. The compute registry keeps offering the old definition
until approval; calling the withheld tool fails with a message naming it.

### Unpinned launcher packages

When a server's `command` and `args` run a package through `npx`, `npm exec`,
`bunx`, `bun x`, `pnpm dlx`, `uvx` or `uv tool run` with a bare name, `@latest`
or a range, the loader logs one WARN at load naming the server and the spec,
because the version it resolves may change between starts
(`internal/mcp/launcher.go`). The warning is advisory: it never refuses, and it is not repeated when a session is rebuilt. A matching
`uv tool install` pin in `install` suppresses it for uvx, which then runs the
installed copy; npm installs do not suppress it, because `npx` can still fetch.
`--with` extras for uvx are not inspected, and git and URL specs are left alone.

---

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
loopback port would permit that port on any host. An isolated tool's client
instead connects over TCP to the relay on loopback inside the tool's own network
namespace, and the relay reaches the proxy over the UDS. No TCP connection leaves
that namespace; its nftables policy, not Landlock, is what stops other egress.

Landlock network rules do not cover UDP or raw sockets. Any future Landlock-net
work would still leave those outside its scope. The separate network namespace
and nftables policy can block non-loopback packets, including UDP; an explicit
DNS allowance is a packet-level exception, not a hostname ACL on DNS queries.
Non-isolated subprocesses can ignore `HTTP_PROXY` and connect directly. That
covers a skill without `network_isolation` and a stdio MCP server without it.
Loading a skill without a `network` list remains allowed and does not imply it
is offline.

### Pathname Unix sockets

Pathname Unix sockets are not network-namespaced, no Landlock right covers
`connect` to one (the abstract-socket scope, ABI 6, covers abstract sockets
only), and seccomp cannot filter by path. Skills and stdio MCP servers are
covered by the [private root](#private-root): a socket that is not under a
granted path does not exist for them. A tool without one, `shell_command` or a
server on a host that refuses user namespaces, can reach anything under `/run`
and `/var/run` that its user may open:

- `systemd-resolved`'s varlink socket or the D-Bus system bus, which resolve
  attacker-chosen names. That is an exfiltration channel that bypasses
  smokescreen and its ACL;
- local HTTP-over-Unix-socket daemons;
- `/var/run/docker.sock` when the service user is in the `docker` group, because
  supplementary groups survive into the user namespace. That is host root.

A host listener outside the tool's policy paths was reached from an isolated
server in a test; the DNS and docker routes are inferred from it. The relay
keeps the host's tree, since it starts before the private root, so its egress
socket needs no grant.

A private root still holds every socket under a granted path. Skills and stdio
MCP servers are granted `/tmp`, so a socket there (an X11 display, an
`ssh-agent`, `tmux`) stays reachable. While `shell_command` keeps the host's
tree, keep the service user out of the `docker` group.

### Best-effort degradation

Landlock installation uses `.BestEffort()`: older kernels enforce only the
filesystem rights their ABI supports. Without Landlock, the call silently
becomes a no-op and adds no filesystem restriction; the subprocess retains
the filesystem access available to its user and namespaces. Other requested
layers, such as seccomp, NoNewPrivs and network isolation, remain independent
and do not replace the missing filesystem policy.

Degradation is now visible, and can be refused. At boot the node logs one WARN
for each mechanism that tool policies use and the host lacks (see
[Boot check](#boot-check)). Each invocation carries an
[enforcement report](#the-enforcement-report) of what applied, and a WARN names
a tool whose policy asked for more than the report shows, once per tool and
mechanism per process. [`[sandbox] require`](#sandbox-require) turns the
degradation into a refusal. Without it the default is unchanged: the tool runs
with less. A configured nftables filter failing installation never degrades;
that error aborts execution.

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

  Parent->>Parent: sandbox.Apply rewrites cmd<br/>cmd.Path = /proc/self/exe<br/>argv = ["lobslaw", "sandbox-exec", "--", "/real/tool", "args..."]<br/>env += LOBSLAW_SANDBOX_POLICY=<b64>, LOBSLAW_SANDBOX_REPORT_FD=3<br/>ExtraFiles += report pipe write end
  Parent->>Fork: clone(Cloneflags: CLONE_NEWUSER|NEWNS|NEWPID|...)
  Note over Fork,Kernel: UID/GID mappings written<br/>by parent before child resumes
  Fork->>Helper: execve(/proc/self/exe sandbox-exec ...)
  Helper->>Helper: Decode policy from env,<br/>unset LOBSLAW_SANDBOX_POLICY
  Helper->>Kernel: prctl(PR_SET_NO_NEW_PRIVS, 1)
  opt network namespace
    Helper->>Kernel: lo up
    Helper->>Helper: start sandbox-relay (loopback to egress socket),<br/>rewrite proxy env
  end
  Helper->>Kernel: landlock_create_ruleset + add_rule + restrict_self<br/>(signal and abstract-socket scopes from ABI 6)
  opt network filtering requested
    Helper->>Kernel: installNetfilter: nftables rules in child netns
  end
  Helper->>Kernel: drop capabilities (bounding, ambient, effective,<br/>permitted, inheritable; securebits NOROOT)
  Helper->>Kernel: seccomp(SET_MODE_FILTER, TSYNC, &bpf)
  alt a required mechanism did not apply
    Helper->>Parent: report {refused}, exit 126, no execve
  else
    Helper->>Parent: report JSON on the pipe, then close it
    Helper->>Target: execve(/real/tool, args, env)
  end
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
| `policy.d/mcp/<name>.toml` | `internal/mcp/sandbox.go` | Per stdio MCP server: extends the built-in default, read at each spawn |
| `InvokeRequest.Sandbox` *(future)* | `internal/compute/executor.go` | Per-invocation override — deferred until a caller needs it |

`Executor.resolvePolicy` walks the chain: **tool-specific → fleet default → nil**. A nil Policy means "no sandbox": `sandbox.Apply` is a no-op, unless `[sandbox] require` is set, in which case it refuses the command. A non-nil empty Policy (`&Policy{}`) short-circuits the chain, making it the way to say "this tool is explicitly unsandboxed even though the fleet sandboxes".

---

## Standard presets

Every preset is **read-only by default**. Operators compose explicit `path:rw` overrides for paths a tool needs to write to — least-privilege posture means the operator has to say "yes I really want this writable".

| Preset | Description | Paths |
|---|---|---|
| `system-libs` | OS executables + shared libraries (RX) | `/usr`, `/bin`, `/sbin`, `/lib`, `/lib64` |
| `system-certs` | TLS CA bundles for HTTPS (RO) | `/etc/ssl`, `/etc/ca-certificates`, `/etc/pki` |
| `dns` | DNS resolver + hosts file (RO) | `/etc/resolv.conf`, `/etc/nsswitch.conf`, `/etc/hosts` |
| `tmp` | `/tmp` scratch space (**RW**) | `/tmp` |
| `devices` | Harmless character devices: null, zero, full, random, urandom, shm | `/dev/null`, `/dev/zero`, `/dev/full`, `/dev/random`, `/dev/urandom`, shm |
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
├── mcp/                     # stdio MCP server policies, one per server name
│   └── minimax.toml         # applies to [mcp.servers.minimax]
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
3. Load `mcp/*.toml` the same way into a separate map (`LoadResult.MCPPolicies`), which only the MCP loader reads; a file's `name` must match its stem.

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
