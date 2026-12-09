---
sidebar_position: 3
---

# From Source

For developers, custom builds, or non-Linux hosts where the Docker image isn't a fit.

## Prerequisites

- Go 1.22+
- Linux (for full sandbox features). macOS works for everything except Landlock + seccomp + nftables — namespacing falls back to chroot+cwd containment.
- Optional: `nft` binary in `$PATH` if you want nftables egress redirection.

## 1. Build

```bash
go build -o ./bin/lobslaw ./cmd/lobslaw
```

For poking at a stopped node's bolt store, the same binary has `lobslaw memory` and `lobslaw session` — see [CLI](/operating/cli). There's also `cmd/backfill-embeddings` if you've changed the embedding model and need to re-index.

## 2. Initialize

```bash
mkdir -p ~/.config/lobslaw
cd ~/.config/lobslaw
~/path/to/lobslaw init
```

Setup asks for an assistant name and shows sample replies for **Direct**, **Warm**, and
**Dry wit**. Press Enter for Direct. The choice is saved in `SOUL.md`, which you can edit
later.

Interactive prompts produce:

- `config.toml` — main config.
- `.env` — secrets, chmod 0600.
- `SOUL.md` — the assistant's display name and writing guidance.
- `data/` — raft state, vector index, episodic memory.
- `audit/` — JSONL audit log.
- `certs/` — generated next.

## 3. mTLS bootstrap

```bash
./bin/lobslaw cluster ca-init \
  --ca-cert certs/ca.pem --ca-key certs/ca-key.pem

./bin/lobslaw cluster sign-node \
  --ca-cert certs/ca.pem --ca-key certs/ca-key.pem \
  --node-cert certs/node.pem --node-key certs/node-key.pem \
  --node-id $(./bin/lobslaw nodeid)
```

For single-node — the common case — the CA private key never needs to leave this host. For multi-node, copy `ca.pem` (only the cert; not the key) to peer hosts and run `cluster sign-node` on each.

## 4. Verify

```bash
./bin/lobslaw doctor --config config.toml
```

Every check should pass. Common surprises:

- `.env` not 0600 → `chmod 0600 .env`
- LLM provider unreachable → wrong endpoint, or smokescreen ACL too tight
- `clawhub_base_url` set without operator policy rule → harmless, but the agent can't actually install

## 5. Boot

```bash
./bin/lobslaw --config config.toml
```

You're up. Send your bot a message.

## Memory on small hosts

On a Raspberry Pi-class node, give the Go runtime a soft memory ceiling. As the
heap nears it the collector runs harder, so the node slows a little instead of
growing until the kernel's OOM killer ends it.

| Host RAM      | `GOMEMLIMIT` |
| ------------- | ------------ |
| 1 GiB         | `384MiB`     |
| 2 GiB         | `768MiB`     |
| 4 GiB or more | `1536MiB`    |

The limit counts only memory the Go runtime manages, which is why it sits well
below the RAM. The embedding model's weights and the bbolt store are
memory-mapped files the kernel pages in and out itself, and skills, MCP servers
and shell commands run as their own processes; the values above leave roughly
half the machine for those.

Leave `GOGC` at its default of 100. `GOGC=off` with a limit is a throughput
setting for a known, steady working set: the collector then waits for the limit,
and a working set that reaches it has the runtime spending up to half its CPU
collecting.

Under systemd, add a drop-in and restart the unit:

```ini
# /etc/systemd/system/lobslaw.service.d/memory.conf
[Service]
Environment=GOMEMLIMIT=768MiB
```

In a container, set `GOMEMLIMIT` in the node's `.env` (`deploy/podman` and
`deploy/docker` both pass it through). Under a container memory limit, read the
table against that limit rather than the host's RAM.

## 6. SIGHUP for cert rotation

When you replace `certs/node.pem` + `certs/node-key.pem`:

```bash
kill -HUP $(pidof lobslaw)
```

Atomic-swap. In-flight TLS connections aren't disrupted; new handshakes pick up the rotated material. See [Cert rotation](/operating/cert-rotation).
