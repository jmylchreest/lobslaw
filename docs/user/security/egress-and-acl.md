# Egress and ACL

lobslaw routes HTTP egress through a **smokescreen forward proxy** with a per-role host allowlist. Skills declaring `network` hosts must also set top-level `network_isolation: true`, so direct connections cannot bypass the proxy through the host network. A manifest with hosts and false or unset isolation is refused at load: proxy environment variables alone are advisory and a subprocess can ignore them.

## Why a forward proxy?

Three properties that other approaches don't give you:

1. **Layer-7 visibility.** The proxy sees the actual hostname being requested (CONNECT for HTTPS, Host header for HTTP), so an ACL can be `["api.github.com", "objects.githubusercontent.com"]` rather than IP CIDR ranges that GitHub rotates.
2. **Per-role separation.** A skill subprocess is told to use `HTTPS_PROXY=http://skill%2Fgws-workspace:<secret>@127.0.0.1:NNNNN`. The role is the basic-auth username and the password is that role's secret; smokescreen checks the pair and applies the matching ACL. Same proxy, same port, different roles.
3. **Default-deny RFC1918.** Smokescreen blocks all private IP ranges by default, so a tool can't pivot to your home network even if it bypasses the proxy's hostname rules via DNS rebinding.

We use [Stripe's smokescreen](https://github.com/stripe/smokescreen) embedded directly into the lobslaw binary — no sidecar process.

## Roles

A **role** is a labelled allowlist. Built-in roles:

| Role | Hosts | Used by |
|---|---|---|
| `llm` | every configured `[[compute.providers]]` endpoint host | agent → LLM |
| `embedding` | embedding endpoint host | embedder |
| `gateway/telegram` | `api.telegram.org` | telegram channel |
| `fetch_url` | configurable; default permissive minus RFC1918 | `fetch_url` builtin |
| `remote/<name>` | the corresponding `[[remote]]` host | `remote_ssh` and `remote_scp` |
| `web_search` | endpoint hosts of the selected `[[compute.search_providers]]` | `web_search` builtin |
| `clawhub` | `clawhub_base_url` host + binary hosts | `clawhub_install` builtin |
| `oauth/<provider>` | per-provider device + token endpoints | OAuth flow |
| `skill/<name>` | hosts declared in skill manifest `network` (requires `network_isolation: true`) | skill subprocess |
| `mcp/<server>` | hosts declared in `[mcp.servers.<name>]` | MCP server subprocess and remote SSE/POST requests. For a stdio server the list binds only with `network_isolation = true`; without it the list is advisory |

Roles are computed at boot in `internal/egress/builder.go` from the merged config. Operators don't write roles directly — they configure the upstream services and the builder synthesises the ACL.

Remote MCP event streams remain open while idle; message POSTs retain the normal
egress request timeout. Both connections use the same server role and host ACL.

## Subprocess wiring

For a non-isolated skill without declared network hosts, the proxy environment has this form:

```
HTTPS_PROXY=http://skill%2Fgws-workspace:<secret>@127.0.0.1:7867
HTTP_PROXY =http://skill%2Fgws-workspace:<secret>@127.0.0.1:7867
NO_PROXY   =                                   # cleared
```

The subprocess's HTTP library does Basic auth on the proxy CONNECT preamble. Smokescreen extracts the role (`skill/gws-workspace`), looks up the hosts allowed for it, and either tunnels or rejects.

The password is that role's secret: an HMAC of the role under a random key the node creates at start-up. The proxy refuses a request whose password doesn't match its role, so a process can only use the role it was given, not a broader one such as `fetch_url` or `remote/<name>`. In-process clients send the same credentials. Secrets change on every restart and are never written to disk.

For netns-isolated skills (`network_isolation: true`) and stdio MCP servers with `network_isolation = true`, the host's TCP loopback is unreachable, so the subprocess's namespace reaches the proxy through the `[security] egress_uds_path` Unix-domain socket. The proxy listens on both transports. The value the node issues has the form `unix://<path>?role=<role>&secret=<secret>`.

Most HTTP libraries cannot use a `unix://` proxy, so the sandbox helper starts a relay inside the namespace and rewrites the proxy variables before the tool starts:

```
HTTPS_PROXY=http://skill%2Fgws-workspace:<secret>@127.0.0.1:<port>   # the relay, inside the namespace
NODE_USE_ENV_PROXY=1                                                  # Node's built-in fetch
```

The relay only copies bytes between that loopback port and the socket. It adds nothing and parses nothing: the tool still sends its own `Proxy-Authorization: Basic role:secret`, smokescreen still checks it, and a tool that changes the role in the URL is refused. Any runtime that honours `HTTPS_PROXY` needs no adapter. One that ignores it has no network, because the namespace has no other route; that is the safe failure. Node's built-in `fetch` reads the variables only from Node 24 onward.

The TCP proxy environment alone is advisory: a separate program can ignore it.
Isolation and nftables block direct egress for an isolated tool, and the relay is
its only way out. Omitting `network` remains valid without isolation and does
not guarantee offline execution.
In-process lobslaw HTTP clients use the proxy as their transport, with a lint rule
preventing direct client construction outside the egress package.

## Configuring egress

Most egress configuration is **derived** from other config blocks (provider endpoints, channel definitions, skill manifests). The handful of explicit knobs:

```toml
[security]
egress_upstream_proxy        = "http://corp:8080"     # if behind a corporate proxy
egress_allow_private_ranges  = false                  # NEVER true in production
egress_allow_ranges          = ["100.64.0.0/10"]      # explicit RFC1918 holes (e.g. tailnet)
egress_uds_path              = "/tmp/lobslaw-egress.sock"  # required when any skill uses netns
fetch_url_allow_hosts        = ["api.example.com"]    # narrow fetch_url to specific hosts
clawhub_base_url             = "https://clawhub.ai"
clawhub_binary_hosts         = ["github.com", "objects.githubusercontent.com"]
```

`egress_allow_private_ranges = true` is a footgun and only acceptable in single-machine dev setups where the LLM endpoint is also on loopback.

**`security.egress_allow_ranges` applies to every role and every port**, including permissive `fetch_url`, so use the narrowest range that works.

Shared address space (`100.64.0.0/10`, which includes tailnets, `198.18.0.0/15` and the `0.0.0.0/8` "this network" block) and NAT64 or 6to4 addresses that embed a private IPv4 address are refused for every role except `remote/<name>` roles, unless an `egress_allow_ranges` entry covers them or `egress_allow_private_ranges` is set. `fetch_url` also applies its own in-process guard to these ranges regardless, which neither setting lifts.

A `[[remote]]` address (resolved `/32` or `/128`, or `allow_cidr`) is admitted only for its `remote/<name>` role. Every other role is refused that address on every port, checked after DNS resolution, so another hostname pointing at it is refused too. Only an explicit `egress_allow_ranges` entry overrides this.

### Reaching a service on your own network

The hostname allowance is necessary but not sufficient. Smokescreen refuses private IP ranges regardless of the ACL, so a backend on the local network is denied even though its host is in the role.

The common case is a self-hosted SearXNG in the same compose file. `endpoint = "http://searxng:8080/search"` puts the `web_search` role's host in the ACL, but the name resolves onto the bridge network and the IP filter rejects it. Open the one network it is on rather than all of RFC1918:

```toml
[security]
egress_allow_ranges = ["172.16.0.0/12"]   # the compose bridge, not 10/8 as well
```

lobslaw warns at boot when a selected search provider is on a private or bare-label address and neither `egress_allow_ranges` nor `egress_allow_private_ranges` is set, because the alternative is a proxy denial that names neither the range nor the setting that fixes it.

### Reaching the host from inside a container

`host.containers.internal` is the portable way for a container to reach a service on its host — an outbound `callback` address, or an LLM endpoint you run locally. **Check what it resolves to before assuming `egress_allow_private_ranges` covers it.**

It is not always RFC1918. Under rootless podman with **pasta** networking it resolves to a **link-local** address:

```console
$ podman exec <container> getent hosts host.containers.internal
169.254.1.2     host.containers.internal
```

169.254.0.0/16 is RFC 3927, not RFC 1918, so `egress_allow_private_ranges = true` does **not** admit it and the request is refused with `HTTP 407` from the proxy. Name the range explicitly:

```toml
[security]
egress_allow_ranges = ["169.254.0.0/16"]   # host.containers.internal under rootless pasta
```

Other runtimes resolve it differently — a bridge address under rootful podman or Docker Desktop, something else again under gVisor or a VM-backed runtime — so resolve it on the deployment you actually run rather than copying a range from here:

```bash
podman exec <container> getent hosts host.containers.internal
```

The same applies to any egress target reached by a name the container resolves itself. The hostname allowance and the IP filter are separate checks, and both have to pass.

## ACL hot-reload

The egress builder rebuilds the ACL on every `config.toml` SIGHUP. Live connections aren't disrupted; new tunnels are evaluated against the new ACL. See `internal/egress/smokescreen.go:Reload`.

## Verifying egress

The `lobslaw doctor` command exercises each role with a known-good and known-bad target:

```bash
lobslaw doctor --check egress
```

Outputs:

```
PASS  egress role=llm                           openrouter.ai:443 reachable
PASS  egress role=skill/gws-workspace          oauth2.googleapis.com:443 reachable
PASS  egress role=skill/gws-workspace          attacker.com:443 BLOCKED (expected)
FAIL  egress role=clawhub                      clawhub.ai:443 BLOCKED — set [security] clawhub_base_url
```

## Common pitfalls

- **"Request rejected by proxy"** — the role's allowlist doesn't include that host. Either narrow what the agent is asked to do, or extend the role (typically by configuring the upstream service in the right block).
- **`clawhub_install` fails reaching clawhub.ai** — `[security] clawhub_base_url` not set. Setting it both opens the egress role *and* enables the install pipeline.
- **A skill needs allowed hosts** — add them to the manifest's `network` list and set top-level `network_isolation: true`. Configure `[security] egress_uds_path` and ensure the skill supports the UDS proxy transport.

## Reference

- `internal/egress/builder.go` — role assembly from config
- `internal/egress/smokescreen.go` — embedded forward proxy
- `internal/egress/doc.go` — package overview
- `pkg/config/config.go` — `SecurityConfig` schema
