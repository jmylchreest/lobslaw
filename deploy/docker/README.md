# lobslaw docker stack

Single-node compose deployment: a one-shot init container that signs
this node's mTLS cert, the node itself, and a shell sidecar.

The quick start deliberately enables anonymous development REST with
`anonymous_rest_scope = "public"` and `allow_remote_anonymous = true`: Docker bridge
connections appear remote to the process. Both Compose manifests publish the gateway
on host loopback only. Keep that publication restricted; do not forward it or expose
it through an unauthenticated proxy. An empty scope now requires authentication even
on loopback and cannot be overridden by `allow_remote_anonymous`.

The REST scope leaves `unknown_user_scope` empty, so unmapped Telegram and Slack
users remain rejected. Before sharing the deployment, configure asymmetric `[auth]`
with `require_auth = true`, clear `anonymous_rest_scope`, and set
`allow_remote_anonymous = false`. See [channel authentication](../../docs/user/CHANNELS.md).

## Updating the container

The node checks its persistent data format during normal startup. For compatible
updates, recreate the Lobslaw container using its existing volumes, configuration,
certificates, and `LOBSLAW_MEMORY_KEY`. Supported old state is migrated before the
node starts serving; startup publishes a private core-data backup in the data
volume before migrating populated unversioned state. Logs identify the checked
formats and backup path. Current data is reused on subsequent restarts.

Historical logs with ambiguous schema provenance require the explicit offline
workflow, and cluster-wide contract changes wait for compatible, ready members.
See [Data upgrades and recovery](../../docs/user/operating/data-migrations.md).
Do not remove the data volume or regenerate its memory key when updating.

## Layout

```
deploy/docker/
├── docker-compose.yml      stack definition (3 services + 5 volumes)
├── config.toml             host-editable lobslaw config (bind-mounted ro)
├── SOUL.md                 host-editable soul (bind-mounted rw)
├── .env.example            copy to .env, fill in secrets + hostname
├── .gitignore              keeps .env + secrets/*.pem out of git
└── secrets/                CA material — populate before first up
    ├── ca.pem              cluster CA public cert
    └── ca-key.pem          cluster CA private key (never copied to lobslaw)
```

## Filesystem inside the lobslaw container

| Path                  | Mode | Source                       | Purpose                                     |
| --------------------- | ---- | ---------------------------- | ------------------------------------------- |
| `/usr/local/bin`      | ro   | image                        | the lobslaw binary                          |
| `/bin`, `/usr/bin`    | ro   | image (debian:12-slim)       | shell + GNU userland, curl, git             |
| `/lobslaw/usr/local`  | rw   | persistent volume            | where `binary_install` lands tools          |
| `/etc/lobslaw/certs`  | ro   | cert-init → compose secret CA| node cert + node key + CA public cert       |
| `/etc/lobslaw/*`      | ro   | host bind mount              | config.toml (ro) + SOUL.md (rw)             |
| `/var/lobslaw/data`   | rw   | persistent volume            | raft.db + state.db + snapshots + models     |
| `/var/lobslaw/audit`  | rw   | persistent volume            | audit.jsonl ring                            |
| `/var/lobslaw/skills` | rw   | persistent volume            | skill directories, `<name>/manifest.yaml`   |
| `/workspace`          | rw   | host bind mount              | `~/.config/lobslaw/workspace` from the host |

To add a skill, copy its directory into the volume; the node imports
`/var/lobslaw/skills/<name>/manifest.yaml` without a restart:

```sh
docker compose cp ./<name> lobslaw:/var/lobslaw/skills/
```

PATH is
`/lobslaw/usr/local/bin:/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin`,
so a tool installed at runtime wins over an image-baked one of the same
name.

Earlier versions of this stack seeded a busybox baseline into
`/lobslaw/bin` from a `tools-init` sidecar, because the runtime image
was distroless and had no shell at all. The image is debian-slim now and
ships a real userland, so the sidecar, the `tools-bin` and
`tools-runtime` volumes, and `/lobslaw/usr/bin` are all gone.

## First-time setup

### 1. Generate the cluster CA (once per cluster, not per node)

```bash
# From the repo root, anywhere with a built lobslaw binary:
mkdir -p deploy/docker/secrets
go run ./cmd/lobslaw cluster ca-init \
  --ca-cert deploy/docker/secrets/ca.pem \
  --ca-key  deploy/docker/secrets/ca-key.pem
```

For a multi-node cluster, copy `ca.pem` + `ca-key.pem` to each
host's `deploy/docker/secrets/` — every node signs against the same
CA. The CA private key never enters the running lobslaw container.

### 2. Configure environment

```bash
cd deploy/docker
cp .env.example .env

# Generate a memory key.
echo "LOBSLAW_MEMORY_KEY=$(head -c 32 /dev/urandom | base64)" >> .env

# Edit .env: set LOBSLAW_HOSTNAME, LOBSLAW_MINIMAX_API_KEY, etc.
$EDITOR .env
```

### 3. Make sure the workspace dir exists

```bash
mkdir -p ~/.config/lobslaw/workspace
```

### 4. Bring it up

```bash
docker compose up -d
```

First boot does:
1. `cert-init` signs `node-cert.pem` for `$LOBSLAW_HOSTNAME` against
   the CA in `secrets/`.
2. `lobslaw` starts. With no seed_nodes set in `config.toml`, it
   solo-bootstraps a fresh single-voter cluster.

Tail the logs:

```bash
docker compose logs -f lobslaw
```

You should see `raft: bootstrapped a new cluster as sole voter`
followed by an election win.

## Adding a tool the agent can use

The supported route is a `[[binary]]` block in `config.toml`, which the
`binary_install` builtin satisfies (gh-release, brew, curl-sh, apt,
npm/cargo/uvx/pipx). Installs land in `/lobslaw/usr/local/bin`.

For a one-off, drop the binary in by hand:

```bash
docker compose exec tools sh
> wget -O /lobslaw/usr/local/bin/rg https://github.com/.../ripgrep
> chmod +x /lobslaw/usr/local/bin/rg
> exit
```

Either way it is on PATH for `shell_command` immediately — no restart —
and survives `docker compose down/up` in the `binaries-workspace`
volume.

## Multi-node, multi-host (production layout)

Each node gets its own `.env` with a distinct `LOBSLAW_HOSTNAME`.
All nodes share the same `secrets/ca.pem` + `secrets/ca-key.pem`.

On the first node (the bootstrap seed), `config.toml` has no
`seed_nodes` and `bootstrap = true` (the default) — it forms the
cluster.

On every joiner, `config.toml` lists the seed and disables
solo-bootstrap so a startup-time partition can't split-brain:

```toml
[cluster]
bootstrap = false              # refuse to form a fresh cluster

[discovery]
seed_nodes = ["lobslaw-1:7443"]
```

Bring up the seed first, then the joiners. The joiner calls
`AddMember` against the seed; the seed (now leader) calls
`AddVoter`; the new node sees itself in the replicated config and
starts following.

## 3-node cluster on a single host (local testing)

`cluster.yml` defines three nodes wired together on a shared compose
network — useful for exercising the bootstrap/join flow + raft
replication without standing up three machines.

```bash
cd deploy/docker
# 1. CA generation (same as single-node)
go run ../../cmd/lobslaw cluster ca-init \
  --ca-cert secrets/ca.pem --ca-key secrets/ca-key.pem

# 2. .env (memory key + LLM key shared by all three nodes)
cp .env.example .env
echo "LOBSLAW_MEMORY_KEY=$(head -c 32 /dev/urandom | base64)" >> .env
$EDITOR .env       # set LOBSLAW_MINIMAX_API_KEY

mkdir -p ~/.config/lobslaw/workspace

# 3. Bring it up.
podman compose -f cluster.yml up -d

# 4. Watch the bootstrap/join handshake.
podman compose -f cluster.yml logs -f lobslaw-1 lobslaw-2 lobslaw-3
```

Expected sequence:

- `lobslaw-1` (no seeds, `bootstrap=true`):
  ```
  raft: bootstrapped a new cluster as sole voter   reason="no seeds configured"
  election won                                       term=2
  singleton acquired                                 name=telegram-poll
  ```
- `lobslaw-2` and `lobslaw-3` (seed=`lobslaw-1:7443`, `bootstrap=false`):
  ```
  cluster join accepted                              via=lobslaw-1:7443
  raft: joined existing cluster via seeds
  ```
- Back on `lobslaw-1`:
  ```
  cluster member added                               peer_id=lobslaw-2
  raft peer changed                                  peer_id=lobslaw-2 suffrage=Voter
  cluster member added                               peer_id=lobslaw-3
  raft peer changed                                  peer_id=lobslaw-3 suffrage=Voter
  ```

After ~5–10 seconds the three nodes form a quorum-of-3 cluster.
Verify by tailing any node's debug snapshot (every 30s):

```bash
podman compose -f cluster.yml exec lobslaw-1 \
  /usr/local/bin/lobslaw run --log-level debug   # for one cycle
```

…or just look for the periodic `raft cluster snapshot` lines in the
existing logs. `servers=` should list all three.

### Watching the logs

```bash
# All three nodes, follow live (Ctrl-C to detach):
podman compose -f cluster.yml logs -f lobslaw-1 lobslaw-2 lobslaw-3

# One node only:
podman logs -f docker_lobslaw-1_1

# Last 50 lines from each, no follow:
for n in 1 2 3; do
  echo "=== lobslaw-$n ==="
  podman logs --tail=50 docker_lobslaw-${n}_1
done

# Just the cluster-membership decisions (one line per node):
for n in 1 2 3; do
  podman logs docker_lobslaw-${n}_1 2>&1 \
    | grep -E '"msg":"raft: (joined|bootstrapped|resuming)' | tail -1 | jq -c .
done

# Real-time leadership / peer-change events across the cluster:
podman compose -f cluster.yml logs -f --tail=0 lobslaw-1 lobslaw-2 lobslaw-3 \
  2>&1 | grep --line-buffered -E 'raft leadership|raft peer changed|cluster member added|singleton (acquired|released)'

# Errors only (across the stack):
podman compose -f cluster.yml logs --since 10m lobslaw-1 lobslaw-2 lobslaw-3 \
  2>&1 | jq -c 'select(.level == "ERROR")'

# Periodic raft cluster snapshot (every 30s, requires --log-level debug;
# set LOBSLAW_LOG_LEVEL=debug in .env or override per-service environment):
podman logs docker_lobslaw-1_1 2>&1 \
  | grep '"raft cluster snapshot"' | tail -1 | jq -r .servers
```

Logs are JSON by default in containers (auto-detected because stdout
isn't a TTY). Pipe through `jq` for structured filtering. To see them
as plain text instead, set `LOBSLAW_LOG_FORMAT=text` in the
service's `environment:` block.

### Is replication caught up?

A new joiner finishes catching up when its `applied_index` (entries
the FSM has processed) reaches the leader's `commit_index` (entries
a majority has acknowledged). Three ways to check, easiest first:

**(a) Read raft's own log lines.** `pipelining replication` from the
leader to a peer means the peer is caught up enough that the leader
has switched from the rejection-resync mode to streaming mode. Seen
once per joiner shortly after `cluster member added`:

```bash
podman logs docker_lobslaw-1_1 2>&1 | jq -r 'select(.msg=="pipelining replication") | "  \(.peer.ID) caught up"'
```

**(b) Compare commit/applied indexes via the periodic snapshot.**
Requires `--log-level debug`; the 30s `raft cluster snapshot` line
includes both. Restart with debug logging if needed (see below),
then:

```bash
for n in 1 2 3; do
  echo "=== lobslaw-$n ==="
  podman logs --tail=200 docker_lobslaw-${n}_1 2>&1 \
    | grep '"raft cluster snapshot"' | tail -1 \
    | jq '{state, term, commit_index, applied_index, num_peers, last_contact}'
done
```

`applied_index == commit_index` across all nodes → fully caught up.
A small momentary lag (1-2) is normal even in steady state. A
growing lag means a slow follower or a network problem.

**(c) `debug_raft` agent builtin.** When you have an LLM provider
configured, ask the agent: "use debug_raft and tell me the
applied_index on each node." The builtin returns a structured map
including `caught_up` (bool), `applied_lag` (commit minus applied),
plus the full server list — handy for "summarise cluster health"
prompts.

### Switching to debug logs

The 30-second raft cluster snapshot, hclog passthrough from
hashicorp/raft, and the discovery client's per-packet receive lines
are all DEBUG. To see them on a running stack:

```bash
podman compose -f cluster.yml stop lobslaw-1 lobslaw-2 lobslaw-3
LOBSLAW_LOG_LEVEL=debug podman compose -f cluster.yml up -d \
  --no-deps lobslaw-1 lobslaw-2 lobslaw-3
```

(`--log-level` is hoisted to `LOBSLAW_LOG_LEVEL` by main, so the env
var works for both bare-binary and container invocations.)

### Notes for the 3-node local stack

- Only `lobslaw-1`'s gateway is published on the host (port 8443).
  Followers' gateways are still reachable via
  `podman compose -f cluster.yml exec lobslaw-2 ...` if you want to
  test follower-side gateway behaviour.
- Each node has its own data/audit/certs volume
  (`data-1`/`data-2`/…) so they truly persist independently.
- Workspace is shared across all three (single bind mount from
  `~/.config/lobslaw/workspace`) — that's deliberate for local
  testing. If you want per-node workspaces, give each `lobslaw-N`
  service its own bind path.
- Configuration overrides go through env vars: each node's
  `LOBSLAW__CLUSTER__BOOTSTRAP` and
  `LOBSLAW__DISCOVERY__SEED_NODES__0` differ, but they all share the
  same `config.toml` on disk. This is the koanf double-underscore
  override syntax — `LOBSLAW__SECTION__KEY=value` overrides
  `[section] key = value`; arrays use `__N` (zero-indexed) suffixes.
- Tear down + clean wipe:
  ```bash
  podman compose -f cluster.yml down --volumes
  ```

## Cluster reset

To wipe a node's raft state (e.g. after a hostname change leaves
this node orphaned in the persisted config):

```bash
docker compose down
docker volume rm lobslaw_data lobslaw_audit
docker compose up -d
```

Or, less destructive, exec the lobslaw binary against the volume
to wipe only raft (preserve audit):

```bash
docker compose run --rm cert-init \
  /usr/local/bin/lobslaw cluster reset \
  --data-dir=/var/lobslaw/data --yes
```

(Add a `data:/var/lobslaw/data` volume to cert-init's mounts first
if you want to use the second form regularly.)

## Profiles for PGO builds

`go build` defaults to `-pgo=auto`, so `cmd/lobslaw` is built with
profile-guided optimisation whenever `cmd/lobslaw/default.pgo` exists. The
Dockerfile, the release workflow and `make build` all take that default. The
profile has to come from real use, and one 30-second grab from one node is a
poor sample: that node may be idle, load moves through the day, and nodes do
different work. So each node can record its own, all day:

```toml
[debug.profile_capture]
dir = "/var/lobslaw/data/profiles"
```

Every 10 to 15 minutes the node records exactly 30 seconds of CPU profile to
`cpu-<node>-<unix>.pprof` and keeps its newest 288. The random part of the gap
lets captures drift across the hourly session prune and the 02:00 dream rather
than lock onto them. The first capture waits a full gap, so startup is never
profiled, and a window with under one CPU-second of samples is dropped as idle.
`every`, `duration` and `keep` change these; see the configuration reference.

**Overhead.** The profiler costs roughly 1-5% CPU while it samples and nothing
otherwise. The defaults sample at most 30 seconds in every 10 minutes, a 5%
duty cycle, so the average cost is a quarter of a percent at worst. A capture
holds Go's only CPU profiler, so `/debug/pprof/profile` fails while one runs;
when the endpoint gets there first, the capture skips its round.

**Permissions.** The directory is created 0700 and each file is written 0600
through a temporary file and a rename. A CPU profile holds call stacks and
function names, not memory, but it maps what the node spends its time on.

**Collecting.** Leave it on for several days on every Linux node, quiet ones
included, then copy the files to the machine you build on:

```bash
scp 'node-1:/var/lobslaw/data/profiles/*.pprof' profiles/          # native install
docker compose cp lobslaw:/var/lobslaw/data/profiles/. profiles/   # this stack
```

**Merging.** Use the Go toolchain that builds lobslaw:

```bash
go tool pprof -proto profiles/*.pprof > cmd/lobslaw/default.pgo
```

A merge sums samples, which is why every capture is the same length: each node
then weighs in proportion to the CPU it actually spent. Commit `default.pgo`
and the next build uses it.

**One profile, both architectures.** PGO matches functions by name and line
offset, so a profile serves amd64 and arm64 builds alike; only the few
architecture-specific functions miss out. Capture on the Linux nodes that do
the work, not a development Mac, whose syscall and file-handling code differs
and which sees none of the real load.

**Refreshing.** Collect again every release or two. A stale profile never
breaks a build: each function edited since the capture loses its optimisation
on its own, so the benefit fades rather than fails.

## What's intentionally NOT in this stack

- **No python / ruby / jq / openssh** in the lobslaw container. The
  image has a shell, coreutils, curl and git; the heavier runtimes live
  in `Dockerfile.tools` (~120MB). If a skill needs them, either swap the
  `lobslaw` service's `dockerfile:` to `Dockerfile.tools`, or declare a
  `[[binary]]` and let `binary_install` fetch it into
  `/lobslaw/usr/local`.
- **No raft over the public internet.** The mTLS cluster port
  (7443) is published on the host, but a real multi-node deployment
  should keep that port firewalled to the cluster's private
  network. The CA-signed cert is the only auth — anyone who can
  reach the port and present a CA-signed cert is a peer.
- **Exports stay on the data volume by default.** Set
  `[memory.snapshot] recipients` to an age public key and the leader writes
  an encrypted generation every hour to `/var/lobslaw/data/backups`
  (declared as `local-snapshots` in `config.toml`), keeping the newest 24.
  Without recipients nothing is exported and the node logs an error at boot.
  For off-host durability, add a `[[storage.mounts]]` with type `s3` / `r2`
  and point `[memory.snapshot] target` at it. Restore with
  `lobslaw backup restore`; see `docs/user/ARCHIVE.md`.
