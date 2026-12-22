# Security summary

What lobslaw does to keep a household deployment safe, on one page. Each point
links to the page with the detail. Where a protection depends on your config,
this page says so.

## What is isolated

- **Skills and local MCP servers run in a sandbox.** Each runs as a separate
  process confined by Linux namespaces, Landlock, seccomp, dropped capabilities
  and `NoNewPrivs`. On a host that allows user namespaces, it sees only the
  paths it was granted. The sandbox needs Linux: on other systems tools run
  with little or no confinement. See
  [Sandbox](sandbox.md).
- **Network access goes through a filter.** A skill that lists network hosts
  must also set `network_isolation: true`, or it is refused when it loads. Its
  traffic then goes through a proxy that allows only the hosts it listed and
  blocks private addresses, such as your home network, unless you open them.
  See [Egress and ACL](egress-and-acl.md).
- **OAuth tokens are encrypted at rest.** They are sealed with the cluster
  memory key before they are stored. A skill gets only a short-lived access
  token, never the refresh token. See
  [OAuth and credentials](oauth-and-credentials.md).
- **Nodes talk over mutual TLS.** A node will not start without a certificate
  signed by the cluster CA, and peers check each other's certificates. See
  [mTLS](mtls.md).

## What fails closed

- **Strangers.** Unknown Telegram and Slack senders are rejected unless you set
  `[gateway] unknown_user_scope` to give them a scope. Email from a sender not
  listed in the channel's `user_scopes` is left unread.
- **New tools.** Skills and MCP tools cannot be called until you add a policy
  allow rule. The same goes for sensitive built-ins such as the credential,
  OAuth, soul and `clawhub_install` tools. See
  [Policy engine](policy-engine.md#default-seeds).
- **Broken rules.** A policy rule whose condition cannot be checked never
  grants anything: a broken allow is skipped, while a broken deny or
  confirmation still applies.
- **Someone else's approval.** In a group chat, only the person who was asked
  can answer an approval prompt.
- **The web console.** With `[ui-web]` enabled, the node will not start unless
  `[auth] require_auth = true`.

Some protections fail closed only when you turn them on:

- `[sandbox] require` refuses a tool that cannot get the listed protections,
  and stops the node starting on a host that lacks one. Without it, a missing
  protection is logged as a warning and the tool runs with less.
- `[skills] signing_policy = "require"` refuses unsigned or badly signed
  skills. With no trusted publisher keys, it refuses every skill.
- `min_trust_tier` in `SOUL.md` refuses any provider below it, at boot and at
  every failover step. See [Trust tiers](trust-tiers.md).

## What needs approval

- **Shell commands.** Under the default `approval_mode = "standard"`, only
  commands that just read run without asking. Writes, deletes, network use,
  privilege changes and commands lobslaw cannot read all ask first. See
  [Per-command shell approval](policy-engine.md#per-command-shell-approval).
- **Irreversible built-ins.** Tools such as `write_file`, `edit_file`,
  `binary_install` and `memory_forget` ask first by default.
- **Actions after reading outside text.** Once a conversation has read
  something from outside, such as a web page, an email or a pull request,
  tools that send messages or make lasting changes ask before they run. A
  bot's `exposed_actions` setting can refuse them. Owners can opt in to a
  specific same-owner inbox hand-off or a notification to the bot's owner.
  See [Configuration reference](../configuration/reference.md).
- **GitHub writes.** Every comment, review, merge, commit or pull request asks
  for that exact call, unless you add a narrow allow rule for one bot, action
  and repository. See [GitHub](../features/github.md).
- **Skills from ClawHub.** The agent can only propose an install. You review
  it and activate it yourself with the CLI. See
  [ClawHub](../features/clawhub.md).
- **Background work.** A scheduled or delegated task that needs approval waits
  for you or stops. It does not go ahead on its own. See
  [Task approvals](task-approvals.md).

## What lobslaw never does

- **Run anything on the hardline floor.** Wiping the filesystem, formatting a
  disk, piping a download into a shell, or reading `~/.ssh`, `.env` files or
  its own key material is refused, whatever the config or approvals say. This
  catches accidents; it is not a security boundary. See
  [Hardline floor](hardline-floor.md).
- **Let the agent activate a ClawHub skill.** Activation is always a separate
  step you take.
- **Open ports on your router or start a tunnel to the internet.** Whether
  lobslaw is reachable from outside is down to your network and any reverse
  proxy you put in front of it.
- **Give a skill your refresh token.**

## What is left to you

These are the defaults worth knowing about:

- **Unsigned skills are accepted** (`signing_policy = "prefer"`). Set
  `"require"` and add trusted publisher keys to refuse them.
- **The gateway, when enabled, listens on every network interface**, over
  plain HTTP unless a channel supplies a TLS certificate. Unless `[auth] require_auth = true` or
  `unknown_user_scope` is a rejection word such as `deny`, a request without a
  token is treated as an anonymous user with `unknown_user_scope`. Set
  `require_auth` for anything reachable beyond your own machine.
- **Tools that only send messages**, such as `notify`, run without asking in a
  conversation that has not read outside text. Add a `require_confirmation`
  rule if you want a prompt. See [Policy engine](policy-engine.md).
- **Self-learning in `auto` mode can activate skills the agent writes** without
  asking you. It is off by default, and `propose` mode waits for your review.
  See [Skills](../features/skills.md).
- **The audit log is off** until you enable `[audit.raft]` or `[audit.local]`.
- **Anyone who controls a node can read its credentials.** The memory key sits
  in the node's environment, not in a hardware key store.
- **`lobslaw init` leaves the cluster CA key on the first node.** Move
  `ca-key.pem` offline once its peers are signed. See
  [Operator credentials and the two CAs](operator-credentials.md).

## Where to read more

- [Security framework](index.md): the layers and how they fit together.
- [Threat model](threat-model.md): what lobslaw defends against, and what it
  does not.
- [Policy engine](policy-engine.md), [Sandbox](sandbox.md) and
  [Egress and ACL](egress-and-acl.md): the three layers every tool call passes
  through.
- [Configuration reference](../configuration/reference.md): every setting
  named on this page.
