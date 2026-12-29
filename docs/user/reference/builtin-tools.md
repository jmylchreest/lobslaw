# Built-in Tools

Tools that ship with lobslaw. All have `path` starting with `BuiltinScheme://` and run in-process, no subprocess.

## Time + utilities

| Tool | Risk | Description |
|---|---|---|
| `current_time` | read | Current time in user TZ + UTC |
| `notify` | comm. | Channel-agnostic notification — see [Notifications](../features/notifications.md) |

## Filesystem

| Tool | Risk | Description |
|---|---|---|
| `read_file` | read | Read text file content |
| `list_files` | read | Glob-list files in declared mounts |
| `search_files` | read | grep-style search across files |
| `edit_file` | mutating | Pattern-based file edit |

All filesystem builtins respect Landlock — they can only see paths the agent's policy allows.

## Web + fetch

| Tool | Risk | Description |
|---|---|---|
| `fetch_url` | read | HTTP GET via smokescreen (`fetch_url` egress role) |
| `web_search` | read | Pluggable search backend (SearXNG, Exa, or any engine described in TOML) via the `web_search` egress role; configured via `[compute.web_search]` + `[[compute.search_providers]]`. See [Web search](../features/web-search.md) |

## Modality

| Tool | Risk | Description |
|---|---|---|
| `read_image` | read | Vision model on a local image path |
| `read_audio` | read | Audio transcription on a local path |
| `read_pdf` | read | PDF text/image extraction |

Each routes to a provider with the right capability — see [Providers](../configuration/providers.md).

## Memory

| Tool | Risk | Description |
|---|---|---|
| `memory_recall` | read | Top-k semantic search over episodic memory |
| `memory_forget` | mutating | Soft-delete records matching a query |
| `memory_adjudicate` | mutating | Resolve a conflict between two recorded claims |

## Soul

| Tool | Risk | Description |
|---|---|---|
| `soul_get` | read | Effective soul configuration, body, fragments, and override names |
| `soul_tune` | mutating | Tune name, emoji usage, or a bounded style dimension |
| `soul_fragment_add` | mutating | Add a short anecdotal fact |
| `soul_fragment_remove` | mutating | Remove a fragment: literal exact matches win before case-insensitive exact and substring matches. An ambiguous needle removes nothing. |
| `soul_reset` | mutating | Clear an override and inherit the file baseline |
| `soul_history_rollback` | mutating | Restore a prior tuning overlay |

Sensitive — operator-only by default. See [Memory](../features/memory.md).

## Scheduling

| Tool | Risk | Description |
|---|---|---|
| `schedule_create` | reversible | Cron-style recurring task |
| `schedule_pause` | reversible | Pause a scheduled task |
| `schedule_resume` | reversible | Resume a paused task |
| `schedule_cancel` | mutating | Cancel a task |
| `schedule_list` | read | List active tasks |

## Commitments

| Tool | Risk | Description |
|---|---|---|
| `commitment_create` | reversible | One-shot future agent turn |
| `commitment_cancel` | reversible | Cancel before fire |
| `commitment_list` | read | Active commitments |
| `commitment_get` | read | Specific commitment by id |

## Watches

| Tool | Risk | Description |
|---|---|---|
| `watch_create` | reversible | Check something repeatedly; message only when it changes |
| `watch_list` | reversible | Watches with last observation, last change and next check |
| `watch_cancel` | reversible | Stop an active watch |
| `watch_report` | reversible | How a watch check reports its state; only works inside one |

See [Watches](../features/watches.md).

## Council + research

| Tool | Risk | Description |
|---|---|---|
| `list_providers` | read | LLM providers + capabilities |
| `council_review` | read | Multi-provider parallel review |
| `research_start` | reversible | Async planner→workers→synth |
| `research_cancel` | reversible | Cancel an in-flight research task |

## OAuth + credentials

| Tool | Risk | Description |
|---|---|---|
| `oauth_start` | mutating | Begin device flow |
| `oauth_status` | read | Pending / completed flows |
| `oauth_cancel` | mutating | Cancel a pending flow |
| `credentials_list` | read | List stored credentials |
| `credentials_grant` | mutating | Grant a skill access to a credential |
| `credentials_revoke` | mutating | Revoke a grant |
| `credentials_delete` | destructive | Permanently delete a credential |

Sensitive — operator-only by default. See [OAuth and credentials](../security/oauth-and-credentials.md).

## ClawHub + skills

| Tool | Risk | Description |
|---|---|---|
| `clawhub_install` | reversible | Stage a ClawHub proposal for human activation; requires tool and owner-scoped proposal grants |
| `mcp_add` | mutating | Start an MCP server on this node after a pause for one-operation approval. Stdio confirmation shows the name, literal command and arguments, and environment keys, hiding values; approval binds the exact specification, including those values. Session and permanent grants cannot replace it. A remote `url` is offered only with `[mcp] allow_remote`, must reach a configured destination, and asks for confirmation naming it |
| `mcp_list` | read | List wired MCP servers, each with its transport (`stdio` or `sse`). A stdio server also shows what the sandbox applied (`confinement`) and whether its `networks` list is `enforced` or `advisory`; tools withheld because their definition changed appear under `pending_reapproval` |
| `mcp_approve` | communicating | Register an MCP tool that `mcp_list` shows under `pending_reapproval`, and accept its new definition. Takes `server`, `tool` and `sha256` exactly as listed, and asks for confirmation naming the digest and showing the new description and schema (and the approved ones, for a change), marked untrusted and size-capped |

`mcp_add` refuses confirmation summaries over 2,978 UTF-8
bytes before prompting, including when resuming older approvals. The complete
review text must fit every channel; it is never shortened to fit.

## Shell

| Tool | Risk | Description |
|---|---|---|
| `shell_command` | comm./destructive | Execute a shell command in the workspace mount, **on this machine** |

Default-deny. Open with extreme care; this is the most prompt-injection-vulnerable surface.

`ssh` and `scp` are on its hard denylist — see `remote_ssh` below for why that is a feature rather than a gap.

## Remote

| Tool | Risk | Description |
|---|---|---|
| `remote_ssh` | irreversible | Run a command on a configured host over SSH — see [Remote hosts](../configuration/remotes.md) |
| `remote_scp` | irreversible | Copy one file to/from a configured host. `local_path` gets the same guards as `read_file`/`write_file`, in the direction of travel |

**Disabled by default.** Configured via `[[remote]]`, enabled via `disabled_tools` below.

## Debug

Operator introspection. Each returns what the node currently believes,
not what the config file says — the point of them is catching the gap
between the two.

| Tool | Risk | Description |
|---|---|---|
| `debug_tools` | reversible | Every tool registered on this node, after `disabled_tools` has been applied |
| `debug_policy` | reversible | The policy rules in force, in evaluation order |
| `debug_storage` | reversible | Storage mounts, their roots and their modes |
| `debug_memory` | reversible | Record counts per memory bucket |
| `debug_soul` | reversible | The soul text as loaded |
| `debug_raft` | reversible | Raft term, leader and peer state |
| `debug_scheduler` | reversible | Scheduled tasks and commitments |
| `debug_providers` | reversible | Configured providers, their models and health |
| `debug_version` | reversible | Build version and commit |
| `debug_sandbox` | reversible | The sandbox policy actually applied to subprocesses |
| `debug_mcp` | reversible | MCP servers and the tools they contributed |

**Disabled by default.** They describe the deployment rather than act
on it, and describing the deployment is something a steered model can
be talked into doing out loud in whatever channel it is answering:
`debug_soul` returns the persona text, `debug_providers` the endpoints
and models, `debug_policy` the rules gating every other tool. Eleven
descriptions also sit in the tool list of every turn, for tools an
operator reaches for occasionally.

Enable them with `disabled_tools = ["remote_*"]` — naming only the
remote family leaves the debug family on. See below for why that is a
replacement rather than an addition.

## Disabling tools

`compute.disabled_tools` is a list of glob patterns matched against tool **names**. A matching tool is never registered, so the agent does not see it in its tool list and cannot call it.

```toml
[compute]
disabled_tools = ["remote_*", "debug_*"]
```

### Why registration and not policy

A policy deny leaves the tool in the model's list and refuses each call. The agent keeps trying, the refusals accumulate, and the user reads it as the agent being broken rather than as a setting somebody chose. Not registering the tool means the question never arises.

The two gates answer different questions and both still apply:

| | question | mechanism |
|---|---|---|
| `disabled_tools` | does this tool exist on this node? | registration |
| `[[policy.rules]]` | may this caller use it? | policy engine |

A tool can be registered and denied. A tool that is disabled is not reachable by any rule, because there is nothing to write a rule about.

### Absent is not empty

| value | effect |
|---|---|
| *(absent)* | `["remote_*", "debug_*"]` — the default |
| `[]` | nothing disabled, including `remote_*` and `debug_*` |
| `["remote_*"]` | the debug family **on**, the remote family off |
| `["remote_scp"]` | `remote_ssh` and every `debug_*` on, `remote_scp` off |
| `["remote_*", "debug_*", "shell_command"]` | both defaults, plus the local shell |

The list **replaces** the defaults rather than adding to them. Naming
one family re-enables every other family the defaults had switched
off — which is the point of the third row, and the trap in the fourth.

Deleting the key is **not** the same as setting it to `[]`. An absent key means "I have not decided" and takes the default; an empty list means "I have decided: all of them". `lobslaw init` writes the default out explicitly for exactly this reason — a default nobody can read is a default nobody revisits.

### It covers every source of tools

The gate sits on the tool registry, which is the only place builtins, skill manifests and MCP servers all pass through. A skill or an MCP server declaring a tool named `remote_ssh` is suppressed by the same list; gating in the builtin wiring would have covered the builtins and quietly missed those.

### A bad pattern matches nothing

`disabled_tools = ["[unclosed"]` disables nothing at all. The failure directions are not symmetric: a typo that matches nothing leaves you with a tool still visible and a pattern to fix, while a typo that matched everything would be a node with no tools and no obvious cause.

## Path guards

Every builtin that takes a filesystem path asks the same three questions, in this order:

1. **mount resolver** — does this path exist to the agent, in this mode? Declared by `[[storage.mounts]]`. Absoluteness falls out of this step, because the mount-label form (`workspace/notes.md`) is legitimately relative until it expands.
2. **hardline floor** — `policy.CheckPath`. Three verdicts: allow, **confirm**, deny. No configuration reaches it.
3. **`policy.d/<tool>.toml`** — may *this tool* touch it? Narrowing only.

`read_file`, `write_file`, `edit_file` and the local side of `remote_scp` then open the file through the directory handle of the mount that authorised it (`os.Root`, opened when the mount is registered at startup; if the directory cannot be opened then, file tools refuse that mount until the node restarts). A symlink that leads out of the mount is refused as `path_escape`; a relative one that stays inside still works. An absolute symlink is refused even when it points inside the mount, so use relative links in mounts.

Step 1 grants, step 2 refuses, step 3 subtracts. That `policy.d` can never widen is load-bearing rather than stylistic — see [the sandbox notes](../../dev/SANDBOX.md).

`list_files` and `glob` return names rather than content: they run steps 1 and 2 on the directory, then filter individual entries against the floor rather than failing. `shell_command` has a command string rather than a path and tokenises it through `policy.CheckCommandPaths`, which refuses a *confirm* verdict outright because a shell has nowhere to ask.

## Naming convention

`<noun>_<verb>` — `commitment_create`, `memory_recall`, `schedule_cancel`. Skill tools follow `<skill>.<tool>` (`gws-workspace.gmail.send`). MCP tools follow `<server>.<tool>` (`minimax.text_to_image`).

## Reference

- `internal/compute/builtins.go` — registry + helpers
- `internal/compute/builtin_*.go` — one file per logical group
