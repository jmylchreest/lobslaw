# Bots — a principal, not a permission set

How lobslaw names more than one agent, and why a bot's personality
grants it no authority.

## TL;DR

A **bot is a principal**. Everything that already decides against a
principal — memory ownership, policy subjects, scheduled-task owners,
audit entries — inherits per-bot isolation for free. A bot's authority
is NOT a field on its record; it runs as `bot:<id>` and the policy
engine decides what that may do, exactly as for any other subject.

Persona (instructions, soul overlay) is how the bot answers, not what
it may do.

| Piece | Where | Shape |
|---|---|---|
| Registry | `internal/memory/bots.go` | Raft record, revision-checked CAS |
| Ownership | `BotRecord.owner` | Explicit human `user:<id>`; empty = nobody |
| Personality | `internal/soul` | One overlay per bot; chief keeps `soul:tune` |
| Turns | `internal/compute.TurnIdentityFor` | Mint `bot:<id>`; never `Resolve()` it |

Turns without `BotID` behave as the main assistant.

See aide decisions `owned-bots` and `compute-teams`.

---

## Teams (opt-in: `FunctionComputeTeams`)

Coordinator selection, specialist delegation and a durable inbox.
Off by default. `--all` enables it. Ordinary compute does
not seed teams or register team tools.

| Piece | Where | Shape |
|---|---|---|
| Team | `GroupRecord` | Single human owner; empty = inaccessible |
| Coordinator | `GroupRecord.coordinator_bot_id` | An ordinary bot with that role |
| Inbox | `BotInboxItem` | Raft queue, `LOG_OP_CLAIM`, drain loop |
| Delegation | `ask_bot` / `tell_bot` / `inbox_post` | Registered only when teams is on |

```mermaid
flowchart TB
  subgraph gate ["FunctionComputeTeams"]
    Groups[GroupRecord]
    Inbox[BotInboxItem]
    Tools["ask_bot / tell_bot / inbox_post"]
    Drain[inbox drain loop]
  end
  Channel[Telegram / Slack / REST] -->|BotID on turn.Request| Agent
  Channel -->|binding or this user's coordinator| Groups
  Tools -->|snapshot edge and inherited ceilings; return promptguard detectors in receipt| Inbox
  Workspace[Authenticated Hearth owner workspace] -->|private audience unless the job carries outside material| Inbox
  Workspace -->|scheduled occurrence with always notification marker| Scheduled[Execute saved request now]
  Scheduled --> Inbox
  Completion -->|scheduled result or failure| Notices[Owner notification outbox]
  Drain -->|scan and persist finding; restore ceiling and audience; mint recipient principal and claims| Agent
  Agent -->|original claim revision and holder| Completion[Raft completion]
  Completion -->|one transaction| Receipt[terminal result in sender inbox]
  Agent -->|WrapContext untrusted| Peer[peer bot text]
```

Empty group owner is nobody, never public. Channel routing uses an
explicit binding or **that user's** coordinator. A missing binding
does not fall into another person's team.

`ask_bot` requires both a declared edge and the same nonempty human owner at the recipient. It creates a child-local budget that also charges every expense to the parent, without changing the parent's caps. `Without("ask_bot")` is enforced at invocation as well as advertisement; an empty allowlist does not re-grant it. A child requiring confirmation returns a blocked-operation error and is not journalled as completed. Peer text is wrapped with `promptgen.WrapContext`. `TurnBudget.Tighten` runs on both `Run` and `Resume`.

Team tools receive the curated builtin default grants; operators can narrow them with policy. Their handlers independently enforce record ownership. Restore mode pauses the drain. Terminal completion and the correlated sender receipt commit atomically; read results with `inbox_list` status `all`. Synchronous exchange journals are inserted directly as terminal records, never runnable intermediate work.

`[compute-teams].ask_timeout` defaults to 90 seconds per synchronous child turn.
`work_timeout` defaults to five minutes per queued item or team-task leg. The
inbox worker computes `ClaimExpiresAt` before proposing the claim, using a lease
of at least ten minutes and at least twice the work timeout. The FSM persists
the timestamp carried in the entry. Workers check expiry before proposing a
takeover. Completion still requires the original claim revision and holder,
so a stale worker cannot overwrite a successor.

Once a task is linked, the inbox item waits and the task approval claim fences
execution. The approval leader issues bot task leases of at least 15 minutes
and at least twice the larger configured timeout, subject to the saved task
expiry. Initial and resumed inbox task legs stop before the recorded task
claim expires, leaving time to commit their result. Set matching timeouts on
workers and Raft members.

The drain scans inbox subjects and bodies with `promptguard` before building a
turn. Matches still arrive wrapped as untrusted, with a trusted lobslaw warning
naming the detectors. A Warn log records only the item ID, sender and detector
names. `inbox_post` and `task_create` also return a `promptguard` detector list
when matched, without blocking or changing the stored message. The warning is
visible in the existing task transcript and posting receipts; inbox status views
have no separate finding field or badge.

Queue admission is checked in the serialized Raft apply path for both posts and
terminal-to-pending retries. Claimed work still occupies its slot. A local count
alone cannot enforce capacity when two callers race for the last slot. Pruning
carries the scanned revision and checks that the current record is terminal;
a retry that wins the race makes that prune a conflict, not a deletion.

```mermaid
sequenceDiagram
  participant Scan as Retention scan
  participant User as Owner retry
  participant FSM as Raft FSM
  Scan->>FSM: Read terminal item at revision N
  User->>FSM: Retry expected revision N
  FSM->>FSM: Check capacity, commit pending at N+1
  Scan->>FSM: Delete expected revision N
  FSM-->>Scan: Conflict; keep retried work
```

### Audience across handoffs

`ask_bot` copies `SharedConversation` from the trusted turn identity. Queued
`tell_bot`, `inbox_post` and `task_create` work stores the same fact in
`BotInboxItem.shared_conversation`. Task admission combines the request, caller
and inbox restrictions: shared wins. The worker restores it before invoking the
agent, so connector tools continue to require a private conversation.

The optional field distinguishes explicit private work from legacy records with
no audience. Unknown inbox work runs shared unless `private_review_origin`
proves an authenticated private origin; an explicit shared field still wins.
Terminal reply items retain the originating audience. New audience fields require
active data contract 6; older contracts refuse these writes.

Hearth jobs created by the owner (via console or scheduled runs) are recorded as
owner-written and classified as private. All other jobs — monitor, revise,
handoff, and retries of legacy jobs without owner-written classification — are
recorded as shared and exposed when they carry attached material or when they
were admitted before the owner-written flag existed. New inbox classification
applies only to newly admitted items; legacy jobs saved before this change fail
closed and become shared by default.

### Connector provenance across handoffs

Audience and provenance answer different questions. A private child may read a
connector, but `ask_bot` marks the asking turn derived before returning that
answer. `tell_bot`, `inbox_post`, `task_create`, journals and inbox outcomes carry
the trusted marker; the worker restores it and combines any additional connector
use. Task admission, approval checkpoints, resumed legs, completed evidence and
bounded activity projections retain it. Bot-chat work context combines every
included row before the next agent turn. Missing provenance is unknown, including
responses from an older peer; those results retain the legacy tool-name rules.

The marker is not a tool parameter or parsed message convention. Contract 7
admits the persisted fields; earlier contracts omit them before proposal while
unknown provenance retains the legacy learning rules.

### Narrowing a handoff

`ask_bot`, `tell_bot` and `inbox_post` take an optional `tools` argument: a
comma-separated list of tool names or risk tiers the recipient may use for this
work. It adds one ceiling for that edge, so it intersects with the operator's
`message_ceilings` and anything already inherited; it cannot widen what the
recipient may do, and like any other ceiling it is kept with the queued work.
Queued work and approval checkpoints keep ceilings only from active data
contract 10, so before then `tell_bot`, `inbox_post` and `ask_bot` refuse a
`tools` argument rather than admit work that could lose it; leaving it out works
as before. A supplied but empty list is refused.

### Service-origin inbox work

Service items retain `Sender` and `RequestedBy` as `service:<name>` throughout
admission, waiting, completion and owner-facing projections. `TaskApprovalRecord.owner`
remains the bot's human owner; a requester is attribution, not approval authority.
Owner-posted items keep their existing `operator` sender and human requester.

The gateway supplies restricted task claims naming `bot:<recipient>`, with no
roles or scope, explicit shared audience and classified untrusted exposure.
`turn.IsServiceInbox` recognises only that complete restricted shape. The drain
permits it alongside the existing owner match, and the Raft admission checks
preserve its original sender, requester and claims when linking a claimed item.
A forged requester or elevated claims cannot pass that transition. Upgrade every voter before enabling service-origin work: older binaries require
the inbox requester to equal the task owner. Service posts
require active contract 8; earlier contracts would discard exposure metadata.

The bot's tools and policy still decide what it can do. The shared audience
blocks private connectors on the initial leg and after approval/resume, while
exposure survives reads and checkpoints. The resume worker resolves the human
approval owner from the current bot for service items, without replacing the
service requester or saved bot claims. `inbox_read` and `inbox_list` expose a
turn when returning service content just as for other untrusted inbox content.
The web work card already renders this sender as “asked by service:<name>”.

```mermaid
flowchart LR
    Service[Named service] --> Item[Sender and requester: service name]
    Item --> Admission[Atomic inbox and task admission]
    Human[Bot human owner] -->|owns approvals| Task[Task record]
    Admission --> Task
    Admission --> Retained[Inbox requester remains the service]
    Task --> Run[Recipient bot principal, no human roles or scope]
    Run --> Exposure[Untrusted exposure and shared audience]
    Exposure --> Connector[Private connector refused]
    Exposure --> Pause[Checkpoint for human approval]
    Pause --> Run
```

### Activity timeline reads

`GET /v1/activity` lists the caller's owned bots from the roster and calls
`InboxService.Recent` for each. It does not discover recipients by scanning the
inbox bucket. `Recent` seeks to the end of the `recipient:` prefix in the encrypted
`inbox_activity_v1` derived bucket and walks backwards, returning arrival IDs
newest first regardless of priority.
The execution queue's `List` ordering remains priority descending, then FIFO.

The HTTP limit defaults to 100 (also for zero) and accepts at most 1,000;
negative, malformed, overflowing and oversized limits return 400. The production
read requires a positive limit no larger than `MaxInboxRecentItems` (1,000).
Only those newest summaries are decrypted and decoded. Each summary ciphertext
is checked against `MaxInboxRecentRecordBytes` (16 KiB) before decryption, bounding
input to at most 16 MiB per recipient. Full records have no new size restriction:
large errors, claims and tool lists remain readable through the owner-authorized
`/v1/inbox/{recipient}/{id}` detail route.

The projection contains no prompt body or task claims. Result/error excerpts are
at most 2,048 UTF-8 bytes each; subject is at most 200 bytes. At most 32 tool names
of up to 128 bytes are included; oversized names are omitted rather than turned
into misleading identifiers. Optional identity/link fields (sender, requester,
task, session, correlation) longer than 256 bytes are omitted, never shortened
into a different identifier. Normal links, status, revision, timestamps and usage
are preserved. `truncated_fields` names every abbreviated or omitted field, and
`detail_path` points to the full record. The console labels incomplete summaries,
offers full detail, and does not interpret an omitted task link as an unlinked task.

Recipient IDs obey the existing 63-byte lowercase bot-ID contract. Item IDs are
ULIDs, with optional result suffixes; the projection accepts up to 128 URL-safe
alphanumeric/hyphen/underscore bytes. Malformed or mismatched identities fail
explicitly, rather than aliasing another item's detail route.

Inbox puts, successful CAS updates, completion plus receipt writes, task
admission and archive mutations update the projection in the same bbolt
transaction. Delete removes both records. Startup and snapshot restore rebuild
the projection from authoritative inbox records before publishing the store,
including when an older binary left a stale projection. Rebuild work is a
one-record-at-a-time scan, not a fallback performed by activity requests.
The gateway retains only the global newest K between batches of at most 2K.
Local and remote consoles use this same backend read path.

```mermaid
flowchart LR
  Request[Authenticated activity request] --> Roster[Bot roster]
  Roster --> Owner[Select caller-owned bots]
  Owner --> Recent[Reverse recipient prefix cursor]
  Recent --> Bounds[Count and ciphertext byte checks]
  Bounds --> Decode[Decrypt and decode bounded summaries]
  Decode --> Merge[Bounded global top-K merge]
  Merge --> Response[Newest-first activity]
  Write[Authoritative inbox mutation] --> Tx[Same transaction: inbox plus encrypted summary]
  Tx --> Recent
  Rebuild[Startup or snapshot restore] --> Tx
  Response --> Detail[Owner-authorized full detail on demand]
```

## Specialist working memory

The coordinator chooses relevant saved memories and passes them in the task
text. Specialists receive no automatic saved-memory recall or pinned-memory
blocks, even when executing with the owner's operator claims. The saved-memory,
pinned-memory, dream, and transcript-search tool families are excluded at both
advertisement and dispatch. This also prevents a task from writing a persistent
bot diary; successful specialist turns are not automatically ingested.

Working memory is the task's message/tool-result transcript. A new delegated or
queued task starts with a fresh transcript. An approval continuation retains that
same task's transcript; it does not grant access to saved memory. Results remain
in the task journal for the coordinator to select and pass to later work, rather
than being silently recalled or consolidated as a specialist's long-term memory.

```mermaid
flowchart LR
  Saved[Owner saved memory] --> Main[Coordinator selects context]
  Main -->|explicit task text| Task[Fresh specialist transcript]
  Task -->|tool results| Task
  Task -->|pause and resume same task| Continuation[Shared task approval continuation]
  Continuation --> Task
  Task --> Result[Result returned to coordinator / journal]
  Main -->|next assignment| Next[New specialist transcript]
```

---

## The shape

```mermaid
flowchart LR
  subgraph record [BotRecord]
    ID["id: engineering"]
    Owner["owner: user:alice"]
    Brief[instructions]
    Tools[tools allowlist]
  end
  subgraph principal [Principal]
    BotP["bot:engineering"]
  end
  subgraph overlay [Soul overlay]
    Key["soul:tune:engineering"]
  end
  ID --> BotP
  ID --> Key
  Owner -->|"MayModify"| Human["user:alice"]
  Brief --> Prompt[system prompt]
  Tools -->|"registry filter"| Model[tools the model sees]
  Tools -->|"invocation check"| Dispatch[tool dispatcher]
  BotP --> Policy[policy engine]
```

The tools list filters the advertised registry and is checked again before builtin or skill invocation, including pending calls on resume. The same restriction filters provider-side server tools on every request, including resumed turns and backup providers: a nonempty list must explicitly name each permitted server tool by its configured `type` (for example `openrouter:web_search`). Watch probes withhold all server tools. Policy remains an additional authorization gate. Empty tools means the node default set, not "no tools". GitHub writes are an
exception: `github_comment`, `github_review`, `github_merge`, `github_create_branch`,
`github_commit` and `github_open_pull_request` must be named
explicitly in the bot's tools list. The [GitHub connector](GITHUB.md) defines the
Reviewer, Maintainer and Engineer sets; repository policy can narrow each
bot further. A named bot without a configured resolver fails closed instead of running as a generic agent.

---

## Identity

`identity.Bot(id)` mints `bot:<id>`. It is never reached from
`Resolver.Resolve`. The alias map translates ids that arrived FROM a
channel; putting `"bot:devops"` through Resolve yields
`"user:bot:devops"`, which owns nothing the bot owns and matches no
rule written about it.

```mermaid
sequenceDiagram
  participant Turn
  participant Agent
  participant Resolver
  Turn->>Agent: BotID=devops, Claims.UserID=bot:devops
  Agent->>Agent: identity.Bot("devops")
  Note over Agent: minted, not resolved
  Agent-->>Turn: Principal=bot:devops
  Turn->>Agent: BotID=devops, Claims.UserID=alice
  Agent->>Resolver: Resolve("alice")
  Resolver-->>Agent: user:alice
  Note over Agent: the bot did the work; alice owns it
```

A turn with no `BotID` is unchanged: `Resolve(userID)` as before.

---

## Ownership

`BotRecord.owner` is a human principal (`user:<id>`). Empty owner is
nobody — the record is inaccessible, never public. There is no
unowned-editable fallback.

`MayModify` rejects an empty principal **and** an empty owner.

On boot, unowned records are adopted onto the unique `[[user]]` with
`role:operator`. None or more than one operator leaves them
inaccessible (logged). Owner, once set, is preserved across updates.

Roster reads never adopt unowned legacy bots, including an unowned chief. They
may attach already-owned orphan bots to their owner's team. A user's new default
team gets a stable owner-derived ID, so a second user cannot collide with the
first user's default team or borrow its coordinator.

---

## Personality overlay

The chief's overlay key is the exact pre-existing bytes `soul:tune`.
Changing those bytes would wake an upgraded cluster with a default
personality. Other bots get a suffixed key. Their overlay merges onto
the operator's `SOUL.md` **without** the chief overlay underneath —
"be less sarcastic with me" said to the chief must not retune devops.

```mermaid
flowchart TD
  Baseline["operator SOUL.md"]
  ChiefKey["soul:tune"]
  EngKey["soul:tune:engineering"]
  Baseline --> ChiefTurn[chief / empty BotID]
  ChiefKey --> ChiefTurn
  Baseline --> EngTurn[bot:engineering]
  EngKey --> EngTurn
  EngTurn -->|soul tools select trusted BotID| EngKey
  ChiefTurn -->|soul tools| ChiefKey
  ChiefKey -.->|"must not leak"| EngTurn
```

`SoulTuneRecordIDFor("")` and `SoulTuneRecordIDFor(ChiefBotID)` both
return `SoulTuneRecordID`. A store that does not implement
`BotTuneStore` can serve the chief, but refuses specialist snapshots rather
than leaking chief fragments. A deployment that never creates a bot is unchanged.

Tool mutations require a per-bot writer and fail closed if unavailable. Reads,
tuning, fragments, reset and history rollback all bind to the active turn's
trusted BotID, never a model-supplied argument. Compute-only peers carry that ID
in the typed soul RPCs. Each tool gets a fresh bound adjuster over the current
operator baseline, avoiding a shared mutable current-bot selector.

---

## Persistence

Writes go through Raft (`LOG_OP_CLAIM`) with the same revision CAS as
soul tune. `BucketBots`, `BucketGroups` and `BucketBotInbox` are in
`archiveKinds`; credentials and browser sessions are not. Restore mode
pauses the inbox drain. Inbox archive identities include both recipient and item ID. Imported pending/claimed inbox work is cancelled with an import-pause reason and requires an explicit retry; old leases are never resumed automatically.

Deleting a bot retains a disabled tombstone in `BucketBots`; it disappears from
normal reads and rosters, but its ID can never be reused. Inbox, soul, session,
and memory records retain bot principals, so physically deleting just the
registry record would let a later owner inherit private records. The tombstone
travels in bot archives and Raft snapshots. Choose a new ID when creating a
replacement bot.

---

## Out of scope

- Browser console / SPA (`web/`, `FunctionUIWeb`)
- A default team seeded on ordinary compute
- Per-bot channel tokens / avatars

### Exposed actions

`BotRecord.exposed_actions` is a Raft-backed per-bot setting, not TOML. Owners can
set it through the existing bot create/update API (`exposed_actions` in REST,
`exposedActions` in protobuf JSON). It accepts `approve` (the default for empty
or unknown values), `deny`, and `off`. Unknown values produce a validation warning.
It only narrows ordinary tool authority after reading untrusted content; it
cannot weaken the private-data exposure rule. The main assistant uses `approve`.

The field requires manual data contract 9 activation. During binary rollout,
ordinary writes clear it before proposal/forwarding below 9; strict raw-entry
and archive validation reject it. Reapply the setting after activation. There is
no backfill or new bucket. Each turn resolves its own bot setting, including
resumed tasks and delegated work, so one bot's `deny` does not affect another.

### Notify the owner from an exposed turn

Owners can set `notify_owner_when_exposed` on their bot through the console API.
It defaults to false. When enabled, builtin `notify` skips the exposure
confirmation if `user_id` is omitted or is the bot owner's canonical user ID.
For an exempt call, delivery uses the owner's bound address for the channel
when there is an inbound conversation. Other destinations follow the usual
exposure rules. Promptguard findings still require confirmation, and
`exposed_actions = "deny"` still refuses the call.

### Model chain

`BotRecord.model_role` names a `[[compute.chains]]` label the bot's turns run on.
Owners set it through the bot create/update API (`model_role`) or the Hearth;
the console refuses a label that is not configured. Empty keeps the node's
routing. It is field 8 of the original record, so it needs no contract
activation. See PROVIDERS.md, "How chains route", for precedence and floors.

### Tool ceilings on delegated work

`BotRecord.message_ceilings` is an owner-managed map from target bot ID to
`ToolCeiling.allow`. `may_message` remains the reachability list. The console
settings form and REST/direct APIs let only the sender's owner edit ceilings;
model tools cannot write them. An absent map entry preserves the existing edge
behaviour; a present empty allowance denies every tool. Entries are exact tool
names or `reversible`, `communicating`, `irreversible` risk tiers. Unknown entries
match nothing, and a ceiling never supplies a missing recipient tool.

`ask_bot`, `tell_bot` and `inbox_post` copy the edge into the work before dispatch
or queue admission. Inherited restrictions and a new edge are conjoined, so an
edge edit cannot widen queued work. Each clause retains its sender and recipient
for a policy-denied refusal naming that edge. Restrictions without an edge say
“inherited from delegated work”. The runner installs a private accumulator which
only tightens; model text and tool arguments never enter it.

Contract 10 stores the conjunction and promptguard finding in `work_restrictions`
on inbox items, tasks, continuations, routines and commitments. Task admission and
approval checkpoints preserve the aggregate; resumed turns restore it. Schedule
creation and edits inherit the creating turn's restrictions, and routine
occurrences copy them to their inbox work. Ordinary person-created routines with
no inherited ceiling retain existing behaviour. No ordinary tool list is saved.

The existing executor exposure gate checks ceilings after the hard floor and
policy for builtin, MCP and skill dispatch. A promptguard finding on an inbox
item also requires per-call approval for writes or execution, including reversible
workspace writes. Undeclared effects are treated conservatively; external tools
execute and therefore require approval. Neither session nor always grants satisfy
this action. Existing exposure denials remain denials. The message and
`WrapContext` rendering are unchanged.

Configuration and inherited conjunctions are bounded to 64 clauses, 128 entries
per clause and 128 bytes per entry. Configuration exceeding the limits is refused;
an oversized or malformed inherited conjunction becomes a deny-all ceiling.

Reading or listing legacy inbox items derives a missing promptguard finding before
returning content, so working an item through an inbox tool retains the same
write and execution approval requirement as ordinary task admission.

Reading the answer to a bot's own post no longer narrows that bot by its own
outgoing edge (fixed in this release). Limitation: a routine that ran on an
earlier release may already have the outgoing ceiling stored in its schedule
record and its last occurrence, where lobslaw cannot tell it apart from a
genuinely inherited ceiling, so it keeps it. The symptom is the routine's tools
being refused with `exceeds ceiling <bot> → <recipient>`. Recovery: have the bot
`schedule_delete` the routine and `schedule_create` it again from a clean turn —
for example by asking the bot in a conversation or posting it an owner task —
with the same name, schedule, prompt and params. A routine recreated that way
starts with no inherited restrictions; lobslaw does not repair old records
automatically.

### Trusted hand-off edges

Owners can set `trusted_handoff: true` on a recipient's entry in the sending
bot's `message_ceilings` map. Builtin `inbox_post` skips exposure confirmation
only for that exact, same-owner recipient on an existing `may_message` edge.
Other destinations and tools follow their usual rules. Promptguard findings
still require confirmation, and `exposed_actions = "deny"` still refuses the
call. The recipient inherits the ceiling, exposure and connector provenance.
An empty `allow` still denies every tool, and the recipient's own actions remain
subject to its normal approval rules.
