# lobslaw — Scheduler (Phase 7)

Fires scheduled tasks and agent commitments on time, across a cluster, at most once per firing. Two record types + one loop + a pluggable handler registry.

Three cooperating pieces:

- **`internal/scheduler`** — the sleep-until-due loop, the handler registry, and the CAS-claim submission path.
- **`internal/memory` FSM** — the `LOG_OP_CLAIM` primitive (atomic check-and-set under the FSM's lock) and the scheduler-change callback that wakes the loop when records are written from anywhere in the cluster.
- **`internal/plan`** — PlanService, the write path for commitments and the aggregation surface (`GetPlan`) that backs `/v1/plan`.

The agent loop, policy engine, and channel handlers don't know about the scheduler — they just run whatever the scheduler's handlers dispatch.

---

## Record types

Both live in Raft-replicated bbolt buckets so every voter sees the same state.

- **`ScheduledTaskRecord`** (bucket `scheduled_tasks`) — recurring operator-defined work. Carries a cron expression, `HandlerRef`, `Params`, an optional `shared_conversation`, plus claim fields (`ClaimedBy`, `ClaimExpiresAt`) and fire-tracking fields (`LastRun`, `NextRun`).
- **`AgentCommitment`** (bucket `commitments`) — one-shot user-originated deferred work ("remind me in 2 hours"). Carries `DueAt`, `HandlerRef`, `Params`, a `Status` (pending/done/cancelled), the same claim fields, a `Reason` the `agent:turn` handler uses as a prompt fallback, and for `agent:watch` a handler-owned `Watch` state (see below).

Claim state is scheduler-owned. PlanService strips caller-supplied claim fields on `AddCommitment` so user RPCs can't pre-claim a record.

---

## Sleep-until-due loop

```go
for {
    wait := s.computeSleepDuration(now)    // min(next-due, MaxSleep)
    select {
    case <-timer.C:                         // fire anything due
        s.fireDue(ctx, now)
    case <-s.wakeCh:                        // FSM callback said a record changed
        timer.Stop()
    case <-ctx.Done():
        return nil
    }
}
```

The scheduler never polls. It computes the earliest firing time across all tasks + commitments and sleeps until then — or until a wake signal arrives. `MaxSleep` (default 60s) caps the sleep as belt-and-braces: if the wake callback is ever lost the scheduler self-heals within a minute.

#### Scan cost at scale

`nextDueTime` walks every scheduled task + pending commitment on each wake. Baseline from `BenchmarkSchedulerNextDueTime`:

| Tasks  | ns/op   | Notes                                |
| ------ | ------- | ------------------------------------ |
| 10     | 7,181   | personal-scale (microseconds)        |
| 100    | 66,624  | typical operator-scripted deployment |
| 1,000  | 620,463 | sub-ms — still negligible            |
| 10,000 | 7.1 ms  | within any reasonable tick cadence   |

Classic O(n), ~10× per decade of task count. Works fine through low thousands; at tens of thousands the scan approaches noticeable cost (not a hotspot, but measurable).

**If this becomes a hotspot**, swap `nextDueTime` for a min-heap keyed on `NextRun`/`DueAt`. The heap cost is keeping it in sync with FSM writes — every add/remove/update has to push/pop/reshuffle. That maintenance bookkeeping is the reason not to ship it today: the scan is cheap enough that the complexity doesn't pay off yet. The benchmark is in-tree (`scheduler_bench_test.go`) so a future engineer wondering "is this still fine?" has data instead of intuition.

### Wake propagation

Every FSM apply that touches `scheduled_tasks` or `commitments` fires `FSM.schedulerChange` — a nil-safe callback set by `scheduler.NewScheduler`. It posts a non-blocking send on the scheduler's buffered-of-1 `wakeCh`. Coalesced, so a burst of adds produces one wake.

Critically, this fires on every node — the FSM's `Apply` runs on every voter for every committed log entry, so Node B's scheduler wakes as soon as Node A's `AddCommitment` lands in the replicated log. No separate gossip layer.

Skipped on failed applies (a rejected CAS leaves the store unchanged; nothing to recompute).

---

## CAS claim

`LOG_OP_CLAIM` is a third `LogOp` alongside `LOG_OP_PUT` and `LOG_OP_DELETE`. The FSM's `applyClaim` compares **two** things against the stored record and only writes when both match:

- `LogEntry.ExpectedRevision` against the record's `Revision`, and
- `LogEntry.ExpectedClaimer` against its `ClaimedBy`.

Mismatch on either returns `ErrClaimConflict` through the Raft `Apply` response.

Expiry bypass: a claim whose `ClaimExpiresAt` is in the past counts as unclaimed. Gives a crashed node's abandoned work time to be picked up by the next tick without operator intervention.

### Why the revision, and not just the claimer

`ClaimedBy` cannot distinguish _"nobody holds this"_ from _"somebody held it, did the work, and released it"_ — both are the empty string. Every write also replaces the whole record from the writer's own read. Together those let a writer whose read had gone stale pass the check, which produced three bugs:

- **Double fire.** A and B both scan and see an unclaimed, due task. A claims, runs it, and completes, clearing the claim. B then claims from its original read, succeeds, and the task runs twice.
- **Lost update.** B's write is its entire stale record, so it also rolls `NextRun` back into the past and drops `LastRun` — and the task fires again on the very next scan.
- **Reverted operator edits.** The completion path writes a record cloned at _claim_ time, so disabling a task or changing its schedule while the handler ran was silently undone.

`Revision` is assigned by the FSM and bumped on every write to that record, so it detects staleness directly rather than through a proxy. A successful CAS always writes `expected + 1`, which lets a caller track the new revision without reading it back — necessary, because a write forwarded to the leader returns no FSM response.

`ExpectedRevision` is **required** on `CLAIM` and explicitly optional in the proto rather than defaulting to "no check": a `uint64` whose zero value meant unconditional would hand the unsafe behaviour to anyone who forgot the field.

Dueness stays out of the FSM. Whether a task should fire is a scheduling decision needing a clock the FSM must not read; the revision check already guarantees the scheduler decided against the current record, which is the only thing it was missing.

On conflict, `completeTask` re-reads and retries onto current state rather than giving up — otherwise a lost race leaves `NextRun` un-advanced and the claim held until TTL, stalling the task and then re-firing it. It stops as soon as the record shows the claim is no longer this node's.

### The exactly-one-fires guarantee

```mermaid
sequenceDiagram
  autonumber
  participant A as Scheduler A
  participant B as Scheduler B
  participant Raft
  participant FSM

  par A wakes
    A->>Raft: ClaimTask(id, expected="")
  and B wakes
    B->>Raft: ClaimTask(id, expected="")
  end
  Raft->>FSM: serialize — A's entry first
  FSM->>FSM: current="", expected="" → OK → write ClaimedBy=A
  FSM-->>A: nil (claim won)
  Raft->>FSM: apply B's entry
  FSM->>FSM: current=A, expected="" → ErrClaimConflict
  FSM-->>B: error (claim lost)
  A->>A: dispatch handler
  A->>Raft: Complete task, retaining bot occurrence history (revision CAS)
  Note over B: skip — loop continues
```

Raft serializes the Apply calls. The FSM sees them one at a time under its own mutex. Exactly one writer lands the change; every other caller sees `ErrClaimConflict`.

### In-loop self-claim skip

A subtle case the concurrent-claim test caught: after a scheduler's own `tryFireTask` writes a claim and spawns a handler goroutine, the main loop continues. The handler hasn't yet written back the completion — so the scheduler's next scan sees the task with its own claim still live and (under a naive "skip only other claims" policy) would re-fire against its own live claim.

Fix: `fireDue` skips any task where `extractClaimer` returns non-empty, including self-claims. The scheduler only re-enters a task after its own completion-CAS clears the claim.

---

## Partition caveats

The one genuine edge case where "exactly once" can break: an isolated former-leader that hasn't yet noticed it lost leadership (i.e. still within its lease window). Its local FSM.Apply can succeed, its handler fires, and any side effect the handler performed (sent email, posted message, ran tool) sticks — but the commit never replicates, so the new majority can also fire the same task.

Mitigations, in order of cost:

1. **Accept it** and document. For a personal assistant, a rare duplicate on partition heal is tolerable. The default Raft leader lease is 1 second.
2. **Leader-only scheduler** — only one node walks due records. Simpler, loses the N-nodes-share-work model, and makes the leader a bottleneck.
3. **Idempotent handlers** keyed by `(task_id, fire_timestamp)` so a duplicate dispatch is a no-op at the side-effect layer. Correct long-term answer; each handler opts in.

Shipped today: option 1 + the expectation that handlers will start adopting option 3 as they grow teeth (audit, messaging, commits).

---

## HandlerRegistry

`HandlerRef` → function map, populated at boot. Missing handler releases the claim so a sibling node (with a different handler set) can try — useful during rolling upgrades when only some nodes know about a new ref.

Two registers because task and commitment handlers have different signatures:

```go
type TaskHandler       func(ctx, *ScheduledTaskRecord) error
type CommitmentHandler func(ctx, *AgentCommitment) error
```

Both are expected to be idempotent per the partition caveat. Currently enforced only by convention; a future middleware could wrap a handler in a `(task_id, fire_ts)` de-dup guard.

### Handler-ref namespaces

Handler refs use a `<namespace>:<name>` convention that signals what kind of operation the ref resolves to. Three namespaces exist:

- **`agent:*`** — dispatches through `compute.Agent.RunToolCallLoop` (the LLM agent loop). `agent:turn` runs a prompt ("every morning run this prompt"); `agent:watch` runs a check that re-arms itself and speaks only on change.
- **`memory:*`** — memory-layer Go-native operations registered at boot. Today's member is `memory:dream`, which fires one Dream/REM consolidation pass on the Raft leader (soft-skip on followers).
- **`skill:*`** — reserved for Phase 8 on-disk skills (manifest + handler script + sandboxed subprocess). Not currently used by any built-in handler.

The prefix is a semantic hint only — the scheduler's `HandlerRegistry` treats refs as opaque strings. An operator registering a custom handler can use any prefix they like; the conventions here exist so reading a config.toml tells you at a glance which subsystem handles which task.

### Built-in `agent:turn`

Registered during `node.New` when both a scheduler and an agent are present. Dispatches the record's `Params["prompt"]` (or for commitments, `Reason` as a fallback) through `compute.Agent.RunToolCallLoop` with synthetic `"scheduler"` scope claims and a fresh `TurnBudget` from `cfg.Compute.Budgets`.

A user who wants "every morning check the weather and summarize" asks the agent, which creates the task through its schedule tool with `HandlerRef = "agent:turn"` and `Params.prompt = "check the weather and summarize it"`. Natural-language commitments ("remind me to call the plumber in 2 hours") skip `Params` and let `Reason` drive.

User-owned schedules run as their owner. Their message includes the task ID and
name, the saved prompt, and instructions not to recreate the schedule and to save
progress with `schedule_update(id=<task id>, checkpoint=...)`. The shared
`scheduledTaskBrief` helper also builds bot occurrence briefs. It wraps
`Params["checkpoint"]` as `routine-checkpoint` and previous occurrence evidence as
`previous-occurrence`, both untrusted context through `promptgen.WrapContext`;
empty blocks are omitted.

`schedule_create` stamps `shared_conversation` from the trusted turn identity.
Both direct agent runs and bot inbox occurrences restore it; shared edits to a
routine's prompt or checkpoint permanently mark the routine shared. Later private
edits cannot remove that restriction. Legacy routines with no audience run shared
unless their existing authenticated private bot-chat origin proves otherwise;
`Params["shared"] = "true"` always wins over a private field or origin.

```mermaid
flowchart LR
    Turn[Trusted turn audience] --> Create[schedule_create]
    Create --> Record[Routine with optional shared_conversation]
    Edit[Shared prompt or checkpoint edit] -->|shared wins| Record
    Record --> Direct[Direct agent turn with saved audience]
    Record --> Inbox[Bot occurrence inbox with saved audience]
    Inbox --> Worker[Task worker with saved audience]
```

User tasks do not store successful agent responses. Their only previous
occurrence evidence is `Params["last_error"]`, which the scheduler records on
failure and clears on success. Bot tasks instead read the previous inbox item's
result and error through `Params["last_item_id"]`. No new result field is stored.
Checkpoint updates use the owner's ordinary tool authority; scheduler completion
preserves them when merging a concurrent schedule update.

Bot schedules retain the newest 20 occurrences in `ScheduledTaskRecord.history`.
The scheduler records due time, a fixed dispatch outcome and the occurrence inbox
reference after the handler, including overlap skips, switched-off skips and errors.
Occurrence time is the retry key; completion merges history through its revision
CAS retries while retaining concurrent operator edits. Schedule tools construct or
edit allowlisted fields, so callers cannot supply or replace this evidence. The
limit lives in `internal/scheduler/constants.go`; Hearth keeps its own limit in
`internal/hearth/constants.go`.

The Schedules page reads both histories through an owner-authorised projection.
This leaves cron anchoring, Hearth cadence and both overlap rules unchanged.
See [console operations](CONSOLE_OPERATIONS.md#routine-history) and the
`routine-occurrence-history` aide decision.

Bot briefs retain their inbox reference and `notify_on` instructions. User
notification behaviour is unchanged: their handler has no automatic outcome
delivery, so the bot's `always` wording would promise delivery it cannot provide.
Shared schedules retain their original prompt and approval checks.

Shared schedules are staged disabled and require a separate human activation.
Before each run, `checkSharedTask` checks the installation approval, bound task
content, destination signature policy and byte-for-byte equality with the loaded
skill. A missing approval or changed override refuses execution before the agent
starts. An interactive confirmation request fails the scheduled run; activation
does not answer future tool confirmations.

```mermaid
flowchart LR
    Due[Claim due shared task] --> Approval[Check active approval and bound content]
    Approval --> Signature[Validate signatures against destination trust]
    Signature --> Loaded[Compare loaded skill bytes with approved release]
    Loaded --> Agent[Run agent with normal policy gates]
    Agent --> Confirm{Interactive approval needed?}
    Confirm -->|Yes| Fail[Report incomplete scheduled run]
    Confirm -->|No| Done[Complete]
```

Handler errors are logged; the next tick retries via the regular cron schedule (for tasks) or not at all (commitments — they're one-shot).

A due task whose handler ref is not registered on the leading node is left alone: it is not claimed, it adds nothing to the next-due calculation, and the scheduler logs one warning per ref every ten minutes. This keeps a handler added in a rolling upgrade, or lost in a rollback, from costing a claim and a release on every pass. The task runs as soon as a leader that registers the handler is elected. Commitments are unchanged.

Direct Hob reminders also use the post-delivery completion order: their Hearth
publication is deduplicated by commitment ID. The commitment stays pending while
delivery runs, then completes with a done or failed reminder outcome. Failures
are logged; only the fixed
outcome is exposed in chat receipts and the run history. A successful publication
is logged even though this path does not run an agent turn. Bound notification
channels receive the reminder too; a partial channel failure is also a failed
reminder outcome, with its publication retained. Local-only reminders stay in
the workspace.
Each Hearth request refreshes replicated workspace state so a console on another
voter can read publications made by the scheduler's node.

Relative chat reminders use the timestamp of the server-minted turn ULID, which
approval resumes retain. A positive delay that elapsed during approval is saved
with its original due time, and the tool says that it will run now. Absolute past
times and non-positive delays remain refused.

### Idempotent handlers and `RetryAfter`

A commitment handler registered with `Idempotent()` runs *before* its commitment is completed (at-least-once), and may return `*scheduler.RetryAfter` to leave the commitment pending: `rearmCommitment` moves `DueAt`, releases the claim and writes the record as the handler left it, all under the claim's revision CAS. `generation:poll` uses this to poll a provider job; `agent:watch` uses it to schedule its next check.

### Built-in `agent:watch`

A watch (`internal/watch`) is a commitment that re-arms after every check and messages its owner only when the observed state changes. `watch_create` writes `Params` (prompt, base interval, expiry, failure limit, all clamped to named bounds); `AgentCommitment.watch` (`WatchState`) is written only by the handler, through the scheduler's post-fire CAS. `PlanService.AddCommitment` strips it as it strips claim fields, so no caller can pre-seed the state that decides whether a watch speaks; it also enforces the live contract, identified owner and delivery route.

Each fire runs one probe turn as the owner, without pinned memory or passive recall and kept out of episodic memory, which must end by calling `watch_report(state, summary)`. The builtin validates `state` (whitespace-collapsed, at most 256 bytes, refused if `promptguard` flags it) and records it on a collector carried in the probe's context and bound to the probe's turn id, so a report from any other turn, including one the probe delegated to, reaches nothing. The handler digests `state` alone and replays the previous observation verbatim, inside an untrusted block, into the next probe's prompt so the model reports in the same shape.

A probe runs on a strict allow-list, `watch.ProbeTools`: `watch_report`, `fetch_url`, `web_search` and `current_time`. Everything else is refused: every other builtin, every MCP tool and skill, provider-executed server tools, any name without a tool definition, and any tool that declares `Effects`, since those touch private state (a calendar read is data `fetch_url` could carry out). So a probe cannot read memory, sessions, files or calendars, cannot write anything a later turn would act on (the reason probes also skip episodic ingest), and cannot message anyone or schedule work. `watch.ProbeAllows` is the one predicate. `compute.Agent.taskToolRestriction` and `skillAllowed` apply it on the probe context with the executor's tool definition, so it filters the offered tool list and skill index and refuses at dispatch every call in the probe and in any turn it starts. Residual risk, accepted: a steered probe can still put the watch's own prompt and the content it fetched into a URL through `fetch_url`, bounded by egress policy; nothing private is reachable to leak. Whether the owner hears anything is the handler's decision.

`watch_create` also refuses a watch that could never tell its owner anything. It asks `Node.commitmentReachable`, which checks the same two routes `notifyCommitment` sends along (the notify service, then the originating chat) without sending. Both set `notify.Notification.FallbackToBound`, so a commitment from an inbound-only channel such as REST goes to its owner's bound channels; a console user with no bound channel that dials out is refused before any check is paid for. The flag is opt-in and only commitment delivery sets it: the `notify` tool takes a model-chosen `user_id` and may run for an anonymous REST caller, so its REST path still answers only the originating channel.

| Probe result | State written | Owner told | Next check |
|---|---|---|---|
| Changed (or first report), delivered | digest, observation, `last_changed`; counters reset | once | `base_interval` |
| Changed, not delivered | `failed_runs++`, `last_failure`; digest and observation untouched so the change is seen again | no | backed off as below |
| Unchanged | `unchanged_runs++` | no | `min(base × 1.5^(unchanged+failed), 24h)` |
| No `watch_report`, error or timeout | `failed_runs++`, `last_failure`; observation untouched | no, until `max_failures` | backed off as above |
| Parent context cancelled (shutdown, leadership loss) during the probe or while a change or stop message is sent | nothing | no | immediately, on whichever node claims next |
| `failed_runs` reaches `max_failures` | `stopped_reason = suspended`; commitment done | yes, naming `last_failure` | none |
| `expires_at` reached | `stopped_reason = expired`; commitment done | yes | none |

A stop (suspension, expiry or unreadable settings) is only recorded once its message is delivered: an undelivered one re-arms after `StopRetryDelay` (15m), counted in `stop_attempts`, until delivery succeeds or the owner cancels it. `watch_list` shows it as `stopping` and omits `next_check`, because its next fire only retries delivery. A report made before the agent loop errors still counts.

The next check is never later than `expires_at`, so the expiry message arrives on time. An unchanged run writes nothing beyond the claim and the re-arm every re-arming commitment already costs; the state rides on the re-arm. The probe runs under half the scheduler's effective claim TTL so a slow turn cannot let a second node start the same check.

`watch_cancel` deletes the record. A probe already running when it lands may still send one last message; its re-arm then fails the CAS against the missing record, so the watch is not resurrected.

```mermaid
sequenceDiagram
  autonumber
  participant S as Scheduler
  participant R as Raft/FSM
  participant H as watch.Runner
  participant A as Agent (probe turn)
  participant N as Notify
  S->>R: CLAIM watch (expected revision)
  R-->>S: claimed (revision+1)
  S->>H: Handle(c)
  alt expires_at reached
    H->>N: "I've stopped watching …"
    alt delivered
      H-->>S: nil
      S->>R: CLAIM status=done, watch state
    else undelivered
      H-->>S: RetryAfter(now + StopRetryDelay)
      S->>R: CLAIM DueAt=next, claim released, stop_attempts
    end
  else check due
    H->>A: prompt + last observation (untrusted)
    A->>A: tools, then watch_report(state, summary)
    A-->>H: report, or none
    alt failed_runs reaches max_failures
      H->>N: "I've stopped watching …" naming the failure
      H-->>S: nil, or RetryAfter if undelivered (as above)
      S->>R: CLAIM status=done, watch state
    else changed, unchanged, or failed below the limit
      opt state changed
        H->>N: summary
        Note over H: undelivered: kept back as a failure, seen again next check
      end
      H-->>S: RetryAfter(min(now + backoff, expires_at))
      S->>R: CLAIM DueAt=next, claim released, watch state
    end
  end
```

Registered idempotent because only that ordering can re-arm. The cost is the at-least-once window: a node that dies after notifying but before the completion CAS lands lets the next claimer repeat that one message.

**Data contract 4.** `watch` (field 14 on `AgentCommitment`) is gated by data contract 4 (`lobslaw-data-v4-watch`; see [ROLLING_UPGRADES.md](ROLLING_UPGRADES.md)). Until every member runs a binary that supports 4 and the cluster activates it, a proposal or archive import that sets the field is refused before proposal, and a forwarded or raw command that reaches apply anyway halts the replica rather than applying it (the exposure contract 2 accepted for imports), so a contract-3 binary never applies watch state it would ignore. While 4 is inactive the watch tools stay registered and seeded in policy but are hidden from discovery, `watch_create` refuses with a message naming the upgrade, and an `agent:watch` commitment re-arms `watch.DormantRecheckDelay` later without probing or writing state. Activation needs no restart: the tools and handler read the live contract.

### Built-in `memory:dream`

Registered during `node.New` when both a scheduler and a `memory.Service` are present (Raft-hosting nodes). Dispatches to `memory.Service.DreamRunner().Run(ctx)`, which performs one Dream/REM pass: score → select-top-N → consolidate (if a Summarizer is wired) → prune → dream-session record. See [MEMORY.md](MEMORY.md) for the pass semantics.

Seeded automatically at boot, not declared in config. Its schedule comes from
`[memory.dream] schedule` (default `0 2 * * *`):

```toml
[memory.dream]
schedule = "0 3 * * *"
```

There is no `[[scheduler.tasks]]`. Tasks reach the store from the built-in seeds
and from the agent's own schedule tool; a task table in config is not read by
anything, and one written there is silently ignored.

Cluster behaviour: the scheduler's CAS-claim model means exactly one node per firing wins the claim. The winner's `DreamRunner.Run` then leader-gates — if that node isn't the current Raft leader it soft-skips (returns nil, nil). The next scheduled fire races the claim again, so a leadership change between fires is handled naturally. Worst case on a just-failed-over cluster: one fire silently skipped, the next one succeeds.

`memory:dream` takes no `Params` — the configuration lives on the underlying `DreamRunner` (half-life, max candidates, prune threshold), typically set at memory-service construction from `config.Memory.Dream`.

---

## PlanService

Three RPCs:

| RPC                              | Behaviour                                                                                                                                                                                                                                                                      |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `GetPlan(window)`                | Aggregates pending commitments and enabled scheduled tasks whose next firing is in `[now, now+window]`. Sorted ascending by fire time. Window defaults to 24h. Done / cancelled commitments and disabled tasks are filtered — this is "what's coming," not audit history.      |
| `AddCommitment(AgentCommitment)` | Writes via `LOG_OP_PUT`. Auto-fills `id` (random 32 hex) and `status="pending"`. Strips caller-supplied claim fields. `due_at` required.                                                                                                                                       |
| `CancelCommitment(id)`           | `LOG_OP_CLAIM` with `expected_claimer=""` — fails with `Aborted` if a handler is firing (claim held, not expired), succeeds on pending or on an expired-stale claim (so cancelling a crashed node's work works). Already-done / already-cancelled return `FailedPrecondition`. |

### REST surface

`GET /v1/plan` wraps `GetPlan`. `?window=<duration>` accepts Go-duration syntax (`24h`, `30m`, `1h30m`); invalid values silently fall through to the default. JSON shape kept narrow (`planResponseJSON`) so adding new proto fields doesn't leak into client expectations. With `RequireAuth` the route is 401 without a valid JWT or login cookie — it is a user-data surface, not a health probe.

Not mounted when `RESTConfig.Plan` is nil — minimal deployments don't serve the endpoint.

---

## Boot wiring

```
node.New
 ├─ needsRaft → wireRaft → store + fsm + raft
 │              └─ policySvc, memorySvc, planSvc, scheduler  ← all constructed here
 │                 └─ scheduler.NewScheduler wires the FSM change callback
 ├─ FunctionCompute → wireCompute → agent
 │                     └─ registerAgentTurnHandlers (if scheduler also exists)
 └─ FunctionGateway → wireGateway → RESTConfig{Plan: node.planSvc, ...}
node.Start → spawns scheduler.Run as a goroutine (ctx-cancelled on Shutdown)
```

Scheduler is constructed on any Raft-hosting node. A compute-only node without Raft has no scheduler; that's correct — you can't replicate scheduling state without Raft.

### Exit-criterion test

`TestNodeSchedulerFiresCommitmentAfterBoot` in `internal/node/node_test.go` boots a real node, calls `PlanService.AddCommitment` with a due-now commitment, and asserts a registered handler fires within 5 seconds. Exercises the full chain: gRPC → Raft → FSM callback → wake → CAS claim → handler dispatch.

`TestNodeSchedulerAgentTurnHandler` exercises the built-in `agent:turn` handler: MockProvider captures the agent's ChatRequest and we verify the user-role message equals the commitment's `Reason`.

---

## What's not yet shipped

- **Multi-node end-to-end test.** The scheduler's concurrent-claim test uses two `Scheduler` instances sharing one Raft group; a proper 3-node mTLS test is the Phase 2.6 pattern extended to scheduler. Not blocking — the single-node + shared-Raft path covers the FSM's CAS semantics.
- **AddScheduledTask / RemoveScheduledTask RPCs.** Scheduled tasks are operator-defined, expected to come from config. If the user-facing "tell me to re-run this every Monday" flow lands, we'll add them then.
- **`InFlightWork` / `CheckBackThreads`** fields on `GetPlanResponse`. Currently empty. Populated when the agent gains an in-flight tracker (Phase 10-ish) and the audit bridge lands (Phase 11).
- **Idempotency middleware.** See partition caveats — planned as handler wrapping once real side effects (messaging, audit writes) start being scheduled.

## Ownership

Commitments and scheduled tasks carry an `owner` — the canonical principal from
`[identity.aliases]`, distinct from the `created_for` / `created_by` fields
beside them, which hold the raw per-channel id and so cannot be compared across
channels.

`commitment_list` / `schedule_list` show only the caller's own records plus
unowned ones, and `commitment_cancel` / `schedule_delete` / `schedule_get`
refuse anything else, and the schedule tools see only `agent:turn` records, so a system schedule such as a review discovery task is invisible to them. The refusal is worded identically to "no such record":
ids are handed out by the list tools and are otherwise guessable, so a
distinguishable error would be an oracle for what other people have scheduled.

Records written before ownership existed have an empty owner and stay
actionable by anyone — the alternative is that an upgrade silently orphans every
commitment already scheduled, and a reminder that never fires is worse than one
visible to the wrong person on a node that probably has one user.

### Shared schedule owner delegation

Architectural decision (approved 2026-09-23, PR #361): explicitly activated
shared schedules delegate the bound owner's current roles, resolved on every
run, while retaining `scheduler` scope. Import ownership alone does not activate
execution. The activation preview discloses this delegation, including access to
other tools permitted to the owner. Existing policy, credential and confirmation
checks still apply; interactive confirmation prevents unattended completion.
Content or owner changes invalidate approval. A separate automation role is not
required: explicit activation is the owner's authorization to act on their behalf.

Legacy scheduled turns and commitments return an error naming the confirmation reason when
approval is needed. Recurring tasks save it in `params.last_error` and advance to the next
scheduled occurrence; commitments follow their existing completion ordering and log the error.

## Recurring agent schedule validation

Recurring `agent:turn` tasks have a one-minute minimum recurrence. The shared
`ParseAgentSchedule` parser validates cron syntax and rejects `@every` intervals
shorter than a minute. Five-field cron and calendar descriptors already have
minute resolution; the wait until the first firing is deliberately not used as
the interval, so an hourly task due in one second remains valid.

`schedule_create` validates before writing to Raft. The scheduler also validates
agent tasks before using a stored `NextRun`, covering existing and imported
records. Invalid tasks remain stored and visible, but are skipped with a warning
rather than silently rewritten. Delete and recreate them with a valid schedule.
Internal maintenance handlers retain their existing cadence, and one-shot
commitments are unaffected. `MinFireInterval` remains a retry-loop throttle, not
a recurrence or spending limit.

### Inherited tool ceilings

Contract 10 gives routines and commitments optional `work_restrictions`.
Creation copies the runner's restrictions; edits intersect them with the
editing turn. Dispatch restores the saved restrictions, including when a routine
creates an inbox occurrence. A later bot-edge edit cannot widen an existing
routine. A person-created routine with no delegated ceiling keeps its existing
authority. Ceilings constrain executor dispatch and never grant additional tools.
