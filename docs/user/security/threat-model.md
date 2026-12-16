# Threat Model

What lobslaw defends against, what it doesn't, and the explicit trust boundaries.

## Targets

The system is built to protect:

1. **The operator's credentials** — OAuth refresh tokens, API keys, anything in the credentials bucket. These are the most valuable thing the cluster holds.
2. **The operator's data** — episodic memory, soul fragments, ongoing commitments. Anything written via the Raft log.
3. **The host** — the operator's machine running the cluster, including paths outside the workspace.
4. **The cluster's integrity** — quorum, leadership, snapshot consistency under hostile peers.

## Adversaries

In rough order of likelihood:

### 1. Compromised or malicious skill subprocess

A skill the operator installed has a bug, was supply-chain-compromised, or was deliberately malicious.

**Defended by:** sandbox (namespaces + Landlock + seccomp), egress ACL, declared mounts only, no setuid escalation (NoNewPrivs).

### 2. Prompt injection

The agent reads attacker-controlled content (a fetched URL, a forwarded message, a file in the workspace) and is steered into issuing a tool call the operator didn't intend.

**Defended by:** policy engine (`require_confirmation` for risky tools), PreToolUse hooks (semantic checks), registry constraints (a `read_file` restricted to `/workspace` has limited blast radius even if invoked maliciously), human-in-the-loop confirmations for destructive tools.

The sandbox does **not** defend against this — it bounds blast radius once a tool is running, but cannot tell a legitimate `notify(text="..")` from an injected one. For tools that write, execute, or send data off the host, `require_confirmation` is the right defence, not tighter sandboxing.

### 3. A non-operator user on a shared channel

Someone messages your bot who isn't you. Unmapped Telegram and Slack senders are
rejected when `unknown_user_scope` is empty, whitespace-only or a reserved rejection
word (`denied`, `deny`, `none` or `reject`, ignoring case and surrounding whitespace).
With an allowed fallback, their messages enter the agent loop with that scope claim.

**Defended by:** policy engine — every sensitive tool's allow rules are scoped (`subject = "scope:owner"`). Strangers default-deny on credentials, OAuth, soul mutations. Rate-limit + per-channel quotas live at the gateway.

They also **cannot answer somebody else's confirmation prompt**. The buttons on a
pending confirmation are visible to everyone in a group chat, and a tap used to
resolve it regardless of who sent it — the person who answered was whoever got
there first. The audience is now recorded when the prompt is raised and compared
against the tapper's principal, and a mismatch is refused and explained on their
screen rather than silently ignored.

### 4. A network adversary on the path between nodes (multi-node only)

Someone on the LAN, or a malicious peer reachable on the cluster network.

**Defended by:** mTLS for all inter-node traffic (Raft + gRPC + gateway), per-cluster CA signing every node cert, atomic cert rotation via SIGHUP. A peer with a forged or stale cert can't join consensus.

For single-node deployments this is moot — there is no inter-node traffic.

### 5. A compromised peer node (multi-node only)

One of the cluster's nodes is fully compromised — the attacker has the node's private key, can read the bolt store, can submit Raft entries.

**Defended by:** intentionally limited. Once a peer is compromised, the credentials it held are exposed (encrypted with the cluster MemoryKey, which every node has). Quorum still requires majority — a single compromised node can't unilaterally rewrite history. **Credential rotation post-incident is the operator's responsibility.** The cluster MemoryKey rotation surface is deferred (see DEFERRED.md).

A compromised node also holds the **operator CA private key**, which is online by
design. The attacker can therefore mint operator credentials and administer the
cluster. Whether they can also mint a **node** certificate depends on where the
**cluster CA** key is. It should be on no node: peers verify each other against
the cluster CA alone, and a node that could sign peers would let one compromise
grow without bound, each new peer receiving a full replica and able to admit more.
That is why the two CAs are separate keys rather than one chain.

`lobslaw init` leaves the cluster CA key on the node. It writes `certs/ca-key.pem`
beside the node's own `node-key.pem`, so on a cluster started that way the first
node holds the key, and an attacker who gets into that node can mint node
certificates that peers accept. Move `ca-key.pem` offline once its peers are
signed. [mTLS](mtls.md) describes how to bring it back to sign a later node. See
[Operator credentials and the two CAs](operator-credentials.md).

Recovery is proportionate: rotating the operator CA re-enrols every operator and
leaves node identities untouched. Rotating the cluster CA is a rebuild.

For single-node, full host compromise = full credential exposure (no peers to slow the attacker down). The defence at that point is the OS, not lobslaw.

### 6. A forged or unknown email sender (email channel only)

A stranger mails the bot, or someone spoofs the address of a bound sender.

**Defended by:** a sender must be listed in the channel's `user_scopes`, and unlisted mail is left unread and never answered. A listed sender is believed only when the receiving server named in `trusted_authserv_ids` records a login as that exact address (`smtp.auth`), or, for a domain in `trusted_sender_domains`, a DMARC pass or an aligned SPF or DKIM pass. Only the topmost `Authentication-Results` header is read. Email content is untrusted, and a turn that needs confirmation stops, because email cannot take confirmations.

The operator must:

- list only the receiving server's own name in `trusted_authserv_ids`, and make sure that server removes `Authentication-Results` headers that claim its name;
- list a domain in `trusted_sender_domains` only if its mail service lets each account send solely as its own address. A domain pass does not show which account sent the mail, so another account on that domain could send as a bound address;
- keep `user_scopes` to the people who should be able to instruct the bot.

### 7. A holder of a service token

An outside system with a `[[gateway.services]]` bearer token, or anyone who obtains that token.

**Defended by:** the token must be at least 32 bytes, is held only as a SHA-256 digest and is compared in constant time. A service token is accepted only on `POST /v1/bots/{bot}/inbox`, for the bots in its `may_post` list and the kinds in its `kinds` list. Every other route is refused with 403, and a service token cannot be used as a user credential. The post is recorded as `service:<name>`, runs as the bot's own principal rather than the owner's, and is treated as untrusted. Each service may post 60 items a minute per gateway process.

The holder can still fill the named bots' inboxes (up to 16 KiB per item) and try to steer those bots with the message text. An inbox grant gives no GitHub or Calendar access.

The operator must:

- generate a separate random token of at least 32 bytes for each service, and keep it in a secret reference rather than in the config file;
- list only the bots and kinds that caller needs;
- remove the service, or rotate its token, when the outside system is retired. Reload revokes the old token as soon as it completes.

### 8. Text in a repository steering a GitHub write

A turn that has read untrusted text, such as pull request descriptions, issue comments, diffs or email, may be steered into a GitHub write: a comment, a review, a squash merge, or a branch, commit or pull request. Writes post as the connected GitHub login.

**Defended by:** every GitHub write needs approval for that exact call, unless an exact allow rule for one bot, action and repository applies. An approval is one-shot and bound to a digest of the call's parameters, so it cannot be reused for another write. Repository text cannot waive it, and an explicit `deny` rule always refuses. A bot whose `exposed_actions` is `deny` refuses writes in any turn that has read untrusted content. Writes are refused unless the connection has write access and the audit log is configured, and each write is recorded before it is sent. A merge runs only if the pull request's head still matches the `expected_head_sha` that was approved, and GitHub checks that SHA again within the merge request. An approving or change-requesting review must name the head commit it covers in `commit_id`, and is refused if the pull request has moved on since.

The approval prompt shows every field in full, and a write with a field over 4 KiB is refused.

The operator must:

- read each approval prompt before approving it, since it is the only check on the exact call;
- connect the GitHub App only to the repositories a bot needs, and give each bot only the write actions it needs;
- keep any unattended allow rule to one bot, one action and one repository;
- set `exposed_actions` to `deny` on bots that read untrusted text and should never write.

### 9. The host operating system

Kernel exploits, hardware side-channels, malicious firmware.

**Out of scope.** lobslaw is a process running under the operator's OS; it inherits whatever the OS provides.

## Explicit trust boundaries

| Boundary | Side trusted | Side untrusted | Mechanism |
|---|---|---|---|
| Agent ↔ tool subprocess | agent | subprocess | sandbox (namespaces + Landlock + seccomp + egress ACL) |
| Agent ↔ MCP server | agent | MCP server | stdio servers run under the sandbox on Linux (NoNewPrivs, Landlock, seccomp, no capabilities, a filtered environment); `network_isolation` adds a network namespace so the egress ACL binds, and without it the ACL is advisory. A remote server whose rebuilt session lists a changed tool definition has it withheld until re-approved; stdio servers are pinned but not yet re-compared. Off Linux a stdio server runs unconfined |
| Operator ↔ user-supplied content | operator | content | registry constraints + policy `require_confirmation` + PreToolUse hooks |
| Cluster ↔ peer | cluster member | peer (until mTLS handshake) | mTLS with **cluster** CA verification |
| Cluster ↔ operator | cluster member | operator (until mTLS handshake) | mTLS with **operator** CA verification; `OU=operator` refused on the raft transport, enforced server-side on unary *and* streaming |
| Node ↔ enrolling laptop | neither, until approved | the request | server-auth TLS; the laptop verifies the node via a CA fingerprint obtained out of band, and a human compares the key fingerprint before approving |
| Confirmation prompt ↔ the person who taps it | the person the question was asked of | anyone else who can see the button | the audience is captured when the prompt is raised and compared principal-to-principal; fails closed |
| User ↔ gateway | gateway | user (until claim resolution) | OAuth/JWT or channel-specific (Telegram chat ID + user prefs binding) |
| Email sender ↔ email channel | channel | sender (until the receiving server vouches for the exact address) | `user_scopes` allow list; topmost `Authentication-Results` from a `trusted_authserv_ids` entry; `smtp.auth`, or a domain pass for a `trusted_sender_domains` entry |
| Service token ↔ gateway inbox | gateway | outside system holding a `[[gateway.services]]` token | SHA-256 digest of the bearer token; `POST /v1/bots/{bot}/inbox` only, for listed bots and kinds; 60 posts a minute per service |
| Operator ↔ GitHub writes | operator (approves each write) | the agent, and any repository text it has read | one-shot approval bound to the exact call; `deny` rules; head SHA checked on merge and on approving reviews |
| Storage at rest | reader holding MemoryKey | bytes on disk | bbolt encryption per-bucket via `crypto.Seal` AEAD |

## What the sandbox doesn't cover

The sandbox is the **last line** — it bounds blast radius after policy, hooks, and registry constraints have all let an invocation through. It cannot:

- Distinguish a legitimate tool call from a prompt-injected one. That's a semantic problem the policy engine and hooks address upstream.
- Stop a tool that has been *granted* a scope from using it. If you grant a skill `gmail.readwrite`, it can read and write your gmail.
- Prevent kernel exploits. CLONE_NEWUSER + Landlock + seccomp (which also refuses any further `CLONE_NEW*` from the tool) narrow the kernel attack surface but don't eliminate it.
- Stop a stdio MCP server, or a skill, without `network_isolation` from connecting to a host directly. Its `networks` list is then advisory and `mcp_list` says so.
- Stop a tool connecting to a Unix socket under a path it was granted, `/tmp` included. Those sockets are not network-namespaced, and seccomp and Landlock cannot filter by path. Skills and stdio MCP servers see only their granted paths, but `shell_command`, and any tool on a host that refuses user namespaces, keeps the host's tree and can reach `systemd-resolved`, D-Bus or, if the service user is in the `docker` group, `/var/run/docker.sock`.
- Isolate an MCP server's `install` command from the network. It runs before each start under the server's own sandbox policy and private cache, but without `network_isolation`, because it has to reach the package registry. The exception is a node whose `[sandbox] require` lists `netns`: there an isolated server's install keeps its isolation, and the registry must be in the server's `networks`.
- Guarantee that confinement applied. Landlock degrades silently on a kernel without it. The node warns at boot and per tool, `lobslaw trace` shows what applied to each call, and `[sandbox] require` refuses instead of degrading.

The complementary defence layers are documented in [policy engine](policy-engine.md), [sandbox](sandbox.md), and [egress and ACL](egress-and-acl.md).

## Out of scope (intentionally)

- **Multi-tenant isolation.** lobslaw is single-operator-per-cluster by design. Multi-user is on the roadmap (the `[[user]]` config block is multi-user-ready) but cross-user privacy is not fully audited yet.
- **Hardware HSM integration.** The cluster MemoryKey lives in `.env` or similar today. Vault / SGX / TPM integration is deferred.
- **Anti-tampering on the audit log.** Audit JSONL is append-only and raft-replicated, but the operator with raw bolt access can rewrite it. A merkle-proof scheme is on the roadmap.
- **Process budget enforcement.** `WaitDelay = 500ms` bounds wall-clock; cgroup v2 CPU/memory limits are deferred (current reliance is on namespace + sandbox alone).
