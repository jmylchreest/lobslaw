---
sidebar_position: 3
---

# From Source

For developers, custom builds, or non-Linux hosts where the Docker image isn't a fit.

## Prerequisites

- The Go version declared in `go.mod`.
- Node.js and npm if you want to build the Hob web interface.
- Linux (for full sandbox features). macOS works for everything except Landlock + seccomp + nftables — namespacing falls back to chroot+cwd containment.
- Optional: `nft` binary in `$PATH` if you want nftables egress redirection.

## 1. Build

```bash
# For Hob, build the web interface before compiling Lobslaw:
npm --prefix web ci
npm --prefix web run build

go build -o ./bin/lobslaw ./cmd/lobslaw
```

For poking at a stopped node's bolt store, the same binary has `lobslaw memory` and `lobslaw session` — see [CLI](/operating/cli). There's also `cmd/backfill-embeddings` if you've changed the embedding model and need to re-index.

## 2. Initialize

```bash
./bin/lobslaw init --dir "$HOME/.config/lobslaw"
```

Choose OpenRouter, OpenAI, Anthropic, Ollama, or a custom OpenAI-compatible endpoint.
Use a model that supports tool calling. You can add more than one model; the first
handles chat until you configure a different [main model, backup or routing chain](/configuration/providers).

```mermaid
flowchart LR
    Model[Choose one or more models] --> Key[Choose where keys live]
    Key --> Hob{Enable Hob?}
    Hob -->|Yes| Account[Enrol an existing JWT subject]
    Hob -->|No| Start[Verify and start node]
    Account --> Start
    Start -->|Hob enabled| Chat[Sign in and chat or browse starter hobs]
```

For a model API key, choose an environment variable, a mounted secret file,
Bitwarden, or 1Password. Use the secret manager you already run; a service-injected
environment variable or a mounted file is enough for a small deployment. The wizard
asks for references, so the provider keys stay out of the generated `config.toml`
and `.env`. Make sure the service account running Lobslaw can access any vault or
secret file. For Ollama, start the server and pull your model first, then review
the loopback egress note in the generated config.

The wizard writes `config.toml`, `SOUL.md`, a private `.env` containing the generated
memory key, and the CA and node certificates in `certs/`. It also creates `data/`
and `audit/`. Keep the memory key and the CA key for recovery. Run `init` only for a
new installation; edit `config.toml` to add providers to an existing node.

`init --non-interactive` still accepts `LOBSLAW_INIT_PROVIDER_ENDPOINT`,
`LOBSLAW_INIT_PROVIDER_MODEL`, and the existing `LOBSLAW_INIT_PROVIDER_API_KEY`.
Use `LOBSLAW_INIT_PROVIDER_API_KEY_REF=env:MY_KEY` or `file:/path/to/key` instead
to keep the model key out of `.env`.

## 3. Verify and start

```bash
DIR="$HOME/.config/lobslaw"
./bin/lobslaw doctor --config "$DIR/config.toml" --env "$DIR/.env"
./bin/lobslaw run --config "$DIR/config.toml" --env "$DIR/.env"
```

`doctor` checks credential references and whether configured model endpoints
respond. Send a first message to verify the model accepts the key and can reply.

## 4. Open Hob

If you enabled Hob, the wizard asks for your identity provider’s issuer and
JWKS URL, plus the exact `sub` from your account’s JWT. Use a signing key set
dedicated to this deployment: the current [JWT validator](/configuration/channels#jwt-validation)
does not check token audiences. With the JWT already in `LOBSLAW_LOGIN_TOKEN`:

```bash
./bin/lobslaw login --config "$DIR/config.toml"
```

Enter the one-time code at `http://localhost:8443`. Your coordinator is ready to
chat. When you want to hand off a recurring kind of work, select **Browse starter
hobs** or **Add agent**. Choose a Researcher to check sources, Daily Brief to
summarise what needs your attention, Report Writer to turn notes into reports,
or Watchkeeper to track changes. Each starter shows its tools and suggests a
first task you can edit before sending.

To add another model after setup, open **Settings → Set up a model** in Hob.
Choose its provider, model ID and credential source, then copy the generated
block into `config.toml` on the compute node. The form runs in the browser and
does not save changes to the node. Restart the compute node to apply the edits.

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

## SIGHUP for cert rotation

When you replace `certs/node.pem` + `certs/node-key.pem`:

```bash
kill -HUP $(pidof lobslaw)
```

Atomic-swap. In-flight TLS connections aren't disrupted; new handshakes pick up the rotated material. See [Cert rotation](/operating/cert-rotation).
