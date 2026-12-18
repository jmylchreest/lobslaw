# Policy Rules

How to write `[[policy.rules]]` entries.

For the conceptual model, see [Security → Policy engine](../security/policy-engine.md). This page is the operator-facing how-to.

## Anatomy

```toml
[[policy.rules]]
id          = "owner-soul-tools"
description = "Owner can mutate soul fragments"
priority    = 20
effect      = "allow"
subject     = "scope:owner"
action      = "tool:exec"
resource    = "soul_*"
```

| Field | Required | Type | Notes |
|---|---|---|---|
| `id` | yes | string | Unique within the rule set; surfaces in audit logs |
| `description` | no | string | Free text |
| `priority` | yes | int | Higher = wins; see priority table |
| `effect` | yes | enum | `allow`, `deny`, `require_confirmation` |
| `subject` | no | string | `kind:value` form: `scope:owner`, `user:alice`, `role:admin`; empty or `*` matches everyone |
| `action` | yes | string | `tool:exec`, `shell:run`, `memory:write`, `credentials:read`, `credentials:grant`, `oauth:start`, `clawhub:install` |
| `resource` | yes | string | Glob — `*` matches everything; `soul_*` prefix; `*.send` suffix |

## Rolling out rule changes

```toml
[policy]
rules_revision = 1
adopt_unstamped = false
```

Set a positive `rules_revision` to seed rules when a node gains Raft leadership.
Increase the revision whenever you add, edit, or remove a `[[policy.rules]]`
entry. Deploy the same rule list to every node at a given revision. The cluster
revision is the highest revision on any stored config-owned rule. A node with
a lower revision logs both values and skips config seeding and startup
reconciliation, so an old config cannot overwrite newer rules on promotion.

The default revision of zero keeps startup-only seeding while the cluster
revision is zero. Startup reconciliation on a leader removes config-owned
rules that are absent from eligible config. A leadership change alone leaves
omitted rules in place. If all config-owned rules are removed, the stored
revision returns to zero. Bring every node to the new configuration before
removing the last config-owned rule so a node with an earlier revision cannot
reintroduce rules on promotion.

Upgrade all Raft members to a version that supports `rules_revision` before
enabling it. Older binaries can read the replicated rules and continue to use
their own startup seeding logic.

Earlier releases could store config rules without provenance. A matching ID
may also belong to a manually created rule. Lobslaw keeps unstamped collisions
by default and logs their IDs. After verifying that each reported ID should be
owned by config, set `adopt_unstamped = true` and start an eligible leader or
let an eligible node gain leadership with a positive revision. The adopter
logs each replacement and stamps it with the local revision. You can turn the
setting off after recovery. Rules minted by approvals or with other provenance
keep their ownership.

## Priority conventions

| Range | Use |
|---|---|
| 1 | Built-in seeds: allow or require confirmation according to risk tier — auto-seeded |
| 10 | Reserved; no rule is auto-seeded here today, and sensitive built-ins get no seed at all |
| 20–99 | Operator-declared allow rules |
| 100+ | Overrides + `require_confirmation` for risky tools |
| 1000+ | Hard denies (revoked subjects, emergency stop) |

Higher number wins on conflict. Within the same priority, the engine sorts by id deterministically — but you should always pick distinct priorities so the resolution is obvious.

Built-ins tagged `irreversible` now require confirmation by default. `reversible` and
`communicating` retain allow seeds; `shell_command` uses its command classifier and approval
mode. Sensitive tools without seeds and disabled tools keep their existing exclusions.
For the old behaviour after upgrading, add an explicit allow for the tool and intended subject
at a priority above 1; see the [upgrade note](../security/policy-engine.md#upgrade-note).

## Subject matching

Non-empty subjects must use `kind:value` with a supported kind and a non-empty value, or `*`.
Malformed subjects (e.g. `owner` or `user:`) and unsupported kinds (e.g. `channel:telegram`)
refuse boot, with the rule ID named in the error. Empty subjects and `*` are supported wildcards
that match everyone. See [Security → Policy engine](../security/policy-engine.md) for why.
Available kinds:

| Kind | Source | Example |
|---|---|---|
| `scope` | `Claims.Scope` from gateway auth | `scope:owner`, `scope:public` |
| `user` | `Claims.UserID` | `user:alice` |
| `role` | `Claims.Roles` | `role:admin` |
| Empty or `*` | matches everyone | `""`, `*` |

## Resource glob

Single `*` wildcard, prefix or suffix:

| Pattern | Matches |
|---|---|
| `current_time` | exactly that name |
| `soul_*` | `soul_get`, `soul_tune`, `soul_fragment_add`, `soul_fragment_remove`, `soul_reset`, `soul_history_rollback` |
| `*.send` | `gws-workspace.gmail.send`, `slack.message.send` |
| `*` | every resource (DANGEROUS — only for `priority=1000+` denies) |

Multiple wildcards in the middle (`gws.*.send`) are not supported. Either widen the pattern or write multiple rules.

## Common patterns

### Open up a sensitive built-in to the operator

```toml
[[policy.rules]]
id       = "owner-can-grant-credentials"
priority = 20
effect   = "allow"
subject  = "scope:owner"
action   = "tool:exec"
resource = "credentials_grant"
```

Needed for: `oauth_start`, `oauth_status`, `credentials_*`, `clawhub_install`, `soul_*`, anything you want to use that defaults deny.

### Allow a skill family for owner

```toml
[[policy.rules]]
id       = "owner-can-call-gws-workspace"
priority = 20
effect   = "allow"
subject  = "scope:owner"
action   = "tool:exec"
resource = "gws-workspace.*"
```

### Require confirmation on writes

```toml
[[policy.rules]]
id       = "confirm-before-sending-mail"
priority = 50
effect   = "require_confirmation"
subject  = "scope:owner"
action   = "tool:exec"
resource = "gws-workspace.gmail.send"
```

The agent pauses, the channel asks `[Yes / No]`, the human decides. This is the **single most effective defence against prompt injection** for write tools.

### Stop being asked about a family of shell commands

**Reach for `[compute] approval_mode` first.** Every command is classified by what it does before
the gate asks, and the shipped default already runs read-only commands without asking. If you are
being asked about `uname -a` and `git status`, the mode is doing something other than the default;
if you are being asked about ordinary local writes and would rather not be, `approval_mode =
"trusted"` is the one-line answer.

Approval is a **subset check** against a set of labels, so it is not limited to the three presets:

```toml
approval_mode = ["reads", "writes", "deletes"]   # a throwaway build box
```

See [the policy engine](../security/policy-engine.md) for the label vocabulary. `unreadable` cannot be
approved by any spelling, and a command carrying several labels needs all of them approved — so
the rules below remain the way to say something narrower than a whole label.

Every `shell_command` call is then asked about individually, and *Always allow* grants that one
command — so approving `git status --short` leaves `git push --force` still asked about. That is
deliberate: no rule about argv shape separates `git status` from `ssh host`, so nothing is
generalised automatically.

Generalising is an operator decision, written down where it is visible and revocable:

```toml
[[policy.rules]]
id       = "james-git-is-fine"
priority = 20
effect   = "allow"
subject  = "user:tg-@james"
action   = "shell:run"
resource = "git *"
```

Edit the config **once**, rather than approving every git command forever. The
[hardline floor](../security/hardline-floor.md) still applies underneath — this cannot open up
`rm -rf /`.

Commands with no stable form — pipelines, `&&`, redirects, globs, `$` — are asked about every
time and offer no *per-command* scope button, because no grant could honestly name them. They
evaluate under the reserved resource `!unclassified`; an `allow` on it is the explicit "stop
asking me about compound commands".

Those are exactly the commands an environment-probing agent produces, which is why a confirmation
also offers **Allow reads + writes here** when every label the command carries is one a tap may
approve. A label is nameable even when the command is not, and the grant is recorded per label and
scoped to the conversation like any other session grant — so a mode approving `reads` plus a
tapped grant of `writes` satisfies a command doing both.

It is never offered when any label is `deletes`, `disrupts`, `network`, `privilege` or
`unreadable` — including when the rest of the set would have been fine on its own.

### Allow a public visitor to call read-only tools

```toml
[[policy.rules]]
id       = "public-read-only"
priority = 20
effect   = "allow"
subject  = "scope:public"
action   = "tool:exec"
resource = "current_time"
```

Strangers can ask the time, nothing else. Add to taste.

### Allow MCP tools

MCP tools come from external servers; operator opts in here. Resource patterns support glob:

```toml
[[policy.rules]]
id       = "owner-can-call-minimax"
priority = 20
effect   = "allow"
subject  = "scope:owner"
action   = "tool:exec"
resource = "minimax.*"
```

Tighten by listing specific names:

```toml
resource = "minimax.text_to_image"
```

## Hot reload

`SIGHUP` re-reads `config.toml` and replaces the rule set. New rules apply on the next tool call; in-flight calls keep the rules they evaluated against.

## Auditing what fired

Every evaluation logs to `audit/audit-YYYYMMDD.jsonl`:

```json
{"ts":"2026-04-28T13:45:01Z","action":"tool:exec","resource":"clawhub_install","subject":"scope:owner","decision":"allow","matched_rule":"owner-clawhub-install","priority":20}
```

Search this file when a tool isn't behaving the way you expected — it usually shows immediately whether the rule matched.

## Reference

- `internal/policy/engine.go` — evaluation core
- `internal/policy/rules.go` — TOML schema
- `internal/node/wire_seeds.go` — auto-seeded defaults
- `deploy/docker/config.toml` — annotated example
