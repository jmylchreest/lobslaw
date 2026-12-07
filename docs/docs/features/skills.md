---
sidebar_position: 1
---

# Skills

A **skill** is a sandboxed subprocess that exposes a set of tools to the agent. Skills are the standard extension point — anything you'd want a third-party app to do (read your gmail, post to slack, query a database) is a skill.

## Learn reusable workflows automatically

Enable self-learning on the node that runs the agent:

```toml
[self_learning]
mode = "propose"
review_skill_tool_iterations = 10
review_memory_turn_interval = 10
```

With `propose`, Lobslaw reviews eligible work in the background and drafts a skill or amendment only when it finds a reusable workflow or correction. In private Telegram and Hob chats, a turn can trigger review after enough successful tool calls. The conversation interval also lets the reviewer find lessons that emerge over several turns. A durable job started in private chat can be reviewed once its final result is saved, even below the chat tool threshold. If a job paused for approval, the review uses the evidence from before and after the pause.

Open **Settings → Review learned proposals** in Hob, or send `/learned` in a private Telegram chat. A draft needs your approval before use in `propose` mode. `auto` uses the existing automatic activation rules; `off` (the default when unset) disables self-learning. Group chats, unfinished turns and transcripts containing Calendar tool activity are excluded from automatic review.

Set `review_skill_tool_iterations` to a negative value to turn off tool-triggered chat reviews and completed-job reviews. Set `review_memory_turn_interval` to a negative value to turn off periodic conversation reviews. Use `mode = "off"` to disable both.

## Review proposed skills in Telegram

Use **Review pending skills** on a pending-skill notice, or send `/learned` in a private chat. The queue includes new proposals and amendments to approved skills. `/learned show <id>` opens a specific item.

Each review contains the full instructions, bundled text files, and source turn. Amendments show both the current and proposed content and the rationale. Long reviews arrive as `skill-review.txt`; approval buttons are offered only after the complete review has been delivered.

- **Approve** records your decision for exactly the reviewed content. The result distinguishes a recorded approval from a skill successfully installed on the responding node.
- **Deny** archives a new proposal. For an amendment to an active skill, it discards the amendment and keeps the approved version.
- **Later** closes that review message and leaves the proposal pending. Reopen `/learned` whenever you are ready.

Review buttons expire after 30 minutes and survive node restarts when durable prompts are configured. A changed proposal needs a fresh review. Repeated decisions cannot approve it twice. If applying a decision fails, reopen the queue to check the current state and retry from a fresh review.

This is a human command, not an agent tool: the model cannot approve its own proposals. The node must host the self-learning store and a prompt registry. Policy must explicitly allow `command:exec` on resource `learned` for the user, and they can review only records they own. Group chats and unowned records are refused. Notice allowlists only control who receives reminders; they do not grant approval permission.

For example, to permit the configured owner scope:

```toml
[[policy.rules]]
id = "owner-learned-review"
subject = "scope:owner"
action = "command:exec"
resource = "learned"
effect = "allow"
priority = 20
```

Other channels and operators can continue using `lobslaw learned pending --all`, `show`, `approve`, `accept`, `reject`, and `archive` against a running node.

## Anatomy

To distribute a selected skill and optional recurring schedules, see
[Portable skill sharing](./skill-sharing.md). Local-file publishing, signing,
staged installation and explicit activation are available through `lobslaw skills`.

A skill is:

```
my-skill/
  manifest.yaml         ← what tools it exposes, what it needs
  bin/
    my-skill            ← the binary the invoker spawns
  skills.md             ← optional human-facing docs
```

Manifest:

```yaml
schema_version: 1
name: gws-workspace
version: 1.0.0
description: Google Workspace skill — gmail, calendar, drive

# Tools exposed to the agent
tools:
  - name: gmail.search
    description: Search gmail for messages matching a query.
    parameters_schema:
      type: object
      properties:
        query:
          type: string
        max_results:
          type: integer
      required: [query]
    risk_tier: reversible
    argv: ["gmail", "search", "{{query}}", "--max", "{{max_results}}"]

  - name: gmail.send
    description: Send a gmail message.
    parameters_schema: {...}
    risk_tier: communicating
    argv: ["gmail", "send", ...]

# Capabilities the skill needs
mounts:
  - mount: workspace
    subpath: gws-workspace/cache
    mode: rwx
  - mount: skill-tools
    mode: ro

network_isolation: true         # spawn in own netns; egress via UDS
network:
  - oauth2.googleapis.com
  - www.googleapis.com
  - gmail.googleapis.com

# OAuth credentials the skill needs
credentials:
  - role: google
    required: true

# Sandbox toggles
sandbox:
  no_new_privs: true
  landlock: true
  seccomp: deny-default
```

## Lifecycle

```
┌──────────────────────────────────────────────────────────────┐
│  1. install                                                  │
│     clawhub_install / lobslaw plugin install / manual drop   │
│     ─► writes to skill-tools mount                           │
│     ─► fsnotify picks up manifest.yaml                       │
│     ─► registry.RegisterExternal validates + registers       │
└──────────────────────────────────────────────────────────────┘
                            │
                            ▼
┌──────────────────────────────────────────────────────────────┐
│  2. policy gate                                              │
│     Operator adds [[policy.rules]] resource = "gws-*"        │
│     ─► tool now visible to agent                             │
└──────────────────────────────────────────────────────────────┘
                            │
                            ▼
┌──────────────────────────────────────────────────────────────┐
│  3. credential grant                                         │
│     credentials_grant skill=gws-workspace                    │
│                       cred=google:1234                       │
│                       scopes=[gmail.readonly, ...]           │
└──────────────────────────────────────────────────────────────┘
                            │
                            ▼
┌──────────────────────────────────────────────────────────────┐
│  4. agent calls a tool                                       │
│     policy.Evaluate ─► allow                                 │
│     skills.Invoker.Spawn:                                    │
│       - resolve credentials, refresh if expiring             │
│       - build sandbox.Policy from manifest                   │
│       - exec.Cmd /proc/self/exe sandbox-exec -- bin/...      │
│       - env: HTTPS_PROXY, LOBSLAW_CRED_GOOGLE_TOKEN, ...     │
│     subprocess runs, returns JSON, agent narrates            │
└──────────────────────────────────────────────────────────────┘
```

## Risk tiers

Each tool declares a risk tier. The agent uses these for narration (whether to confirm) and the policy engine uses them to set sensible defaults:

| Tier | Examples | Default policy stance |
|---|---|---|
| `read_only` | `current_time`, `read_file`, `gmail.search` | allow on `scope:owner` |
| `reversible` | `commitment_create`, `schedule_create` | allow on `scope:owner` |
| `mutating` | `soul_tune`, `credentials_grant` | allow on `scope:owner` |
| `communicating` | `notify`, `gmail.send`, `slack.post` | `require_confirmation` recommended |
| `destructive` | `gmail.delete`, `drive.trash_empty` | `require_confirmation` mandatory |

The agent prefers narrating before destructive calls; the policy engine enforces.

## Network and credential isolation

A skill's manifest declares:

- **Mounts** — which storage labels (and optional subpaths) it can see.
- **Network** — allowed hostnames in `network`. A non-empty list requires top-level `network_isolation: true`; false or unset is refused when the manifest loads because proxy environment variables alone are advisory and a subprocess can ignore them. An empty or omitted list still loads without isolation and does not guarantee the skill is offline.
- **Credentials** — which OAuth roles it expects (`role: google` looks up a credential ACL keyed by skill+role).

The invoker:

1. Resolves the credential (refreshes if access token expires within 5 min).
2. Env-injects `LOBSLAW_CRED_<role>_TOKEN` (the access token only — never the refresh token).
3. Sets the proxy URL for egress role tagging. For an isolated skill the sandbox helper starts a relay inside the skill's network namespace, which forwards to the Unix-domain socket configured by `[security] egress_uds_path`, and points `HTTPS_PROXY` at it on loopback. Any runtime that honours `HTTPS_PROXY` works with no adapter; one that ignores it has no network. Node's built-in `fetch` needs Node 24 or later. The helper also drops every capability before the skill starts.
4. Builds `sandbox.Policy` from the mount + sandbox manifest blocks.
5. Spawns through `sandbox.Apply(cmd)` which rewrites to the reexec helper. The helper records which layers applied, and `lobslaw trace` shows them for each call. With `[sandbox] require` set, a skill that would run without a required layer is refused instead.

The skill never sees the refresh token, never sees other skills' credentials, never sees mounts it didn't declare.

## Local development

For developing your own skill without the install pipeline:

```bash
mkdir -p /var/lib/lobslaw/skills/my-skill
cp manifest.yaml /var/lib/lobslaw/skills/my-skill/
cp bin/my-skill   /var/lib/lobslaw/skills/my-skill/bin/
chmod +x /var/lib/lobslaw/skills/my-skill/bin/my-skill
```

The fsnotify watcher picks it up. Add a `[[policy.rules]]` allow for `my-skill.*` and the agent can call it.

## Reference

- `internal/skills/skill.go` — manifest parsing + validation
- `internal/skills/invoker.go` — spawn pipeline (cred fetch, env, sandbox)
- `internal/storage/watcher.go` — fsnotify-based discovery
- `internal/compute/registry.go` — registry RegisterExternal (rejects builtin scheme paths)
- [ClawHub](/features/clawhub) — the recommended distribution channel
