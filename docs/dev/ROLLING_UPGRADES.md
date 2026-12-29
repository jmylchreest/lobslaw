# Rolling data contracts

## Overview

This branch is the rolling-control baseline. The first move from an unversioned
or migration-only binary remains coordinated. Subsequent supported binaries can
coexist while retaining the active cluster contract. Reviewed safe transitions activate automatically once every member is ready;
manual operations remain available for recovery and non-automatic transitions.

The baseline supports contract 1; the team implementation supports 1 and 2.
The embedding-outbox implementation supports the explicit set 1, 2 and 3; the watch-state
implementation supports 1, 2, 3 and 4. Compatibility is an explicit tested set, never an inferred version range.
No arbitrary skipped-release or zero-quorum availability guarantee is made.

## Interfaces and separation

- `internal/dataformat.ContractState`, `Transition` and `Advance` implement the
  deterministic state machine independently of storage, transport and features.
- `Store.ContractState` and `applyUpgrade` persist it in the format metadata bucket.
  Activation, feature schema changes and the replay watermark share one bbolt
  transaction. A stale control command is a deterministic conflict, not an FSM
  fatal error. Unsupported readers are refused before mutation.
- `RaftNode.ChangeUpgrade` owns leader checks, member probes, membership fencing
  and proposal admission. `SetUpgradeProbe` injects authenticated peer discovery.
- `UpgradeService` exposes typed status/change messages. Node wiring owns mTLS
  identity checks and policy evaluation. Configured operators receive separate
  read/write fallback grants, overridden by stored policy; a verified operator
  certificate is still required for changes. Peers may inspect capabilities;
  external changes require operators with the configured role and grant. The internal
  automatic controller has separate code-defined authority limited to eligible plans.

- gRPC interceptors exchange the stable control protocol, required contract and
  supported contract set. Both directions are checked before sending persisted
  data. Compatibility metadata never substitutes for authentication.
- The CLI provides `cluster upgrade status|prepare|finalize|abort|transfer`.

## Transition and failure semantics

1. A binary rollout preserves the active storage/log contract. New-only writes
   are rejected before proposal, including forwarded raw commands and team
   archive imports. `EmbedOutboxUpdate` requires contract 3; `AgentCommitment.watch` requires
   contract 4. Episodic archive imports
   follow the active contract at apply time. New team tools and execution remain disabled.
2. Prepare runs after a Raft barrier and checks every configured member. It commits
   a unique transition ID, expected epoch, target and membership fingerprint.
   The pinned Raft library returns zero from `GetConfiguration().Index()`; the
   stored membership index is therefore the applied barrier fence, and the full
   fingerprint includes IDs, addresses and suffrage.
3. Every applied preparation is a durable restart fence. Membership changes are
   serialized with preparation and rejected while it is pending. A new leader
   barriers before making these decisions; capability probes alone cannot
   authorize a transition.
4. Finalize checks that every member has applied that exact preparation. An
   offline/old member blocks activation even if there is quorum. Finalization
   activates the contract at a single log index. No automatic member removal.
5. Abort retains the old active contract and advances the epoch. Lost responses
   are handled by status and idempotent retries with the same ID. Prepared history
   may remain in snapshots/logs, so supported binary rollback ends at preparation.
6. Leadership transfer uses Raft's catch-up transfer to a verified configured
   voter. It changes no contract and is permitted during a prepared transition.
7. Snapshot bytes are captured at the FSM snapshot boundary into a private
   temporary file, not copied from future state during Persist. This adds disk
   space/copy cost and can briefly pause application while the image is captured.
   Temporary images are removed on normal release; interrupted images are never
   startup candidates. Their bytes remain encrypted.
8. Installed snapshots may leave gaps among retained logs. Preflight tolerates
   missing entries only at/below a fully validated snapshot index; unexplained
   gaps and unsupported entries still fail. Original log bytes remain immutable.

The team branch creates team buckets/indexes only at activation (or while
migrating an already-team-capable historical directory), and keeps contract-1
snapshots readable by baseline binaries. Configured team services are wired once at boot and remain dormant until the
replicated contract activates. Tool discovery/execution, console operations, routing
and inbox draining check the live contract; no shared service pointers are replaced
and no second restart is required. Policy seeding includes dormant tool definitions.

Contract 3 (`lobslaw-data-v3-embed-outbox`) adds the encrypted `embed_outbox`
bucket and log payload 102. Neither that bucket nor the backfill marker exists
below 3. Remember retains its best-effort plain vector PUT with a warning on
failure; Dream does not backfill or drain. Each FSM reads the replicated active
contract when applying episodic/vector writes, including archive imports.
Activation creates the bucket and backfills missing vectors in the same transaction
as the contract and replay watermark. A failed backfill rolls back activation.
The one-shot marker prevents later scans; Dream can also finish backfill for an
already-contract-3 historical directory. Contract-2 format metadata and snapshot
bytes are preserved while 3 is inactive.

Contract 4 (`lobslaw-data-v4-watch`) adds `AgentCommitment.watch` (field 14), the
state a change-only watch keeps between checks. It needs no bucket: the state
lives on the commitment record, and the 3 → 4 activation and migration step only
record the new format. The field walker that gates contract-2 execution metadata
also gates it: a proposal or archive import that sets the field is refused before
proposal below 4, and a forwarded or raw command that reaches apply anyway halts
the replica rather than applying it, the same exposure contract 2 accepted for
imports. Below 4,
`watch_create` refuses, the watch tools are hidden from discovery but stay
registered and seeded in policy, and an `agent:watch` commitment re-arms without
writing state until the contract activates. Contract-3 format metadata and
snapshot bytes are preserved while 4 is inactive. Contracts advance linearly,
1 → 2 → 3 → 4 → 5 → 6 → 7 → 8.

Contract 5 (`lobslaw-data-v5-bot-capacity`) enables the Raft-side ten-hob
workshop limit. Older binaries ignore `LogEntry.bot_group_limit`, so bot
writes omit the field until 5 is active, and the proposal gate refuses
entries that set it prematurely. Activate contract 5 with the manual
prepare/finalize flow after upgrading every member. The catalogue still
shows the workshop limit during rollout.

Contract 6 (`lobslaw-data-v6-work-audience`) admits the optional boolean
`ScheduledTaskRecord.shared_conversation` (15), `BotInboxItem.shared_conversation`
(27), and `Continuation.shared_conversation` (18). Both explicit true and explicit
false need the new reader: old binaries ignore the restriction. The recursive
proposal/apply gate covers inbox admissions, task/prompt continuations and
portable schedule/inbox imports. No bucket or legacy-record backfill is needed.
Unknown legacy audiences fail closed at execution, with only authenticated
private-origin metadata retaining private access. Before proposal or forwarding,
ordinary entries omit only these audience fields below 6, including nested
continuations and task admissions. This keeps existing writes available during
rollout; private work may lose connector access until activation. At 6 the fields
are retained. The entry validator and replica gate remain strict, and portable
imports carrying unsupported audience fields are still refused.

Activate 5 → 6 manually after every configured member supports it. Contract 5
remains a manual prerequisite; neither transition is added to automatic eligibility.
`TestRollingWorkAudience` uses the genuine contract-5 baseline at
`5412257238382b710065e51481740f6a9ed780f6` and exercises both leaders, old snapshot
catch-up, omitted audiences before activation, refused activation, preparation
through restart, activated replication and old-binary refusal. Run it outside a
socket-restricted sandbox:

```sh
LOBSLAW_WORK_AUDIENCE_BASELINE=/tmp/lobslaw-contract-5.test go test -p 1 -parallel 1 -count=1 -timeout 3m -run '^TestRollingWorkAudience$' ./internal/memory
```

Contract 7 (`lobslaw-data-v7-connector-provenance`) adds a trusted tri-state
marker: `UNSPECIFIED` means unknown, `CLEAN` means proven connector-free, and
`DERIVED` means connector-derived. Connector-derived wins when inputs combine;
otherwise any unknown input keeps the output unknown. Message text and tool
arguments never supply this metadata. A new human conversation starts clean;
legacy records, old peer responses and records written during rollout remain
unknown. A private audience alone does not prove connector-free content.

Before proposal or forwarding, the existing recursive work-field preparation
clears contract-7 fields below 7, including nested messages and continuations.
Contract-6 audiences remain intact. Explicit clean and derived fields are both
retained at 7. The strict proposal/apply validator and portable archive validator
still reject fields unsupported by the active contract. No historical record is
backfilled as clean, and opening a database does not activate the feature.

Activate 6 → 7 manually after every configured member supports it. Contract 7 is
absent from automatic eligibility. During rollout, writes remain available but
unknown provenance retains the legacy tool-name rules for learning. Compaction
runs for every marker and stores the combined provenance with its summary.
`TestRollingConnectorProvenance` uses the genuine contract-6 baseline at
`5914410911770f1f485dd0e6f64775fc8d8accdf`, following the contract-6 rolling
harness across both leaders, snapshot catch-up, restart and activation. CI builds
that baseline separately. Run outside a socket-restricted sandbox:

```sh
LOBSLAW_CONNECTOR_PROVENANCE_BASELINE=/tmp/lobslaw-contract-6.test go test -p 1 -parallel 1 -count=1 -timeout 3m -run '^TestRollingConnectorProvenance$' ./internal/memory
```

### Contract 8: untrusted exposure

Contract 8 (`lobslaw-data-v8-untrusted-exposure`) adds `untrusted_exposure`
alongside provenance on the same thirteen protobuf messages. It is a manual
7 → 8 transition with no bucket or backfill. Ordinary proposals recursively omit
this field below 8; strict validation rejects raw unsupported fields. Contract-7
provenance remains intact. Install every member before explicit prepare/finalize.

`TestRollingUntrustedExposure` uses the genuine contract-7 baseline at
`8494d0a3b7ea607abe73b0e291a25cf4a1952df0` and checks omission before activation,
replication after activation, leader changes, snapshots and baseline refusal.
The `untrusted-exposure-upgrade` CI job compiles that baseline separately.

```sh
LOBSLAW_UNTRUSTED_EXPOSURE_BASELINE=/tmp/lobslaw-contract-7.test go test -p 1 -parallel 1 -count=1 -timeout 3m -run '^TestRollingUntrustedExposure$' ./internal/memory
```

## Validation

`internal/memory/rolling_cluster_test.go` runs genuine separate baseline and
candidate binaries over mTLS, with encrypted stores and real Raft transport. It
covers old/new leaders, individual replacements, old-follower snapshot catch-up,
new-only proposal refusal, old-member activation refusal, membership freeze,
prepared-state restart, idempotent finalization, activated writes and old-binary
refusal before/after activation without changing state bytes.

Focused tests cover stale epochs/membership, abort, durable format refusal,
configuration fingerprint identity, snapshot capture timing, snapshot-covered log
gaps, ordinary-proposal control rejection and separate read/write operator grants.
Existing snapshot I/O failure and rollback tests continue to run.

To run against a supported baseline checkout:

```sh
# In the baseline checkout:
go test -c -o /tmp/lobslaw-baseline.test ./internal/memory
# In the candidate checkout:
LOBSLAW_ROLLING_BASELINE=/tmp/lobslaw-baseline.test go test -count=1 -run '^TestRollingMixedBinaries$' ./internal/memory
```

The process harness is skipped without an explicit baseline binary. CI pins these
actual binary pairs against the candidate:

| Baseline | Contracts | Test / environment variable |
|---|---|---|
| `246a8e7d68f71d5e7138eb262a205cceeb51f3e0` | 1 | `TestRollingMixedBinaries` / `LOBSLAW_ROLLING_BASELINE` |
| `5576af6fb9cf7f42259e76b0c19def24d53dd26f` | 1, 2, before automatic readiness | `TestRollingAutomaticUpgrade` / `LOBSLAW_AUTOMATIC_BASELINE` |
| `710748aaa6dbf67d2aa3687b20e35668506b5be5` | 1, 2 | `TestRollingEmbeddingOutbox`, `TestRollingAutomaticOutboxUpgrade` / `LOBSLAW_OUTBOX_BASELINE` |
| `19189b472c8e2812582f2d75f6322654304ce4fb` | 1, 2, 3 | `TestRollingWatchState`, `TestRollingAutomaticWatchUpgrade` / `LOBSLAW_WATCH_BASELINE` |

The contract-2 pair covers old-follower snapshot catch-up, refused outbox writes,
old-member activation refusal, preparation/restart, activation backfill and drain,
and old-binary refusal without changing state bytes. Its automatic counterpart
covers readiness/capability blockers, offline members, leadership changes and
prepared snapshot/restart recovery. These socket-based tests must run outside
restricted sandboxes before compatibility is claimed.

```sh
# Compile commit 710748a as /tmp/lobslaw-contract-2.test, then run in the candidate:
LOBSLAW_OUTBOX_BASELINE=/tmp/lobslaw-contract-2.test go test -race -count=1 -run '^TestRolling(EmbeddingOutbox|AutomaticOutboxUpgrade)$' ./internal/memory
```

The contract-3 pair runs the same sequence for 3 → 4: a contract-3 follower
installs the candidate's contract-3 snapshot, a commitment carrying watch state is
refused until activation and accepted after it, and the contract-3 binary refuses
the activated directory without changing it.

```sh
# Compile commit 19189b4 as /tmp/lobslaw-contract-3.test, then run in the candidate:
LOBSLAW_WATCH_BASELINE=/tmp/lobslaw-contract-3.test go test -race -count=1 -run '^TestRolling(WatchState|AutomaticWatchUpgrade)$' ./internal/memory
```

Future compatibility claims must add an actual binary pair and the corresponding
schema/command migration.

## Limits

This is not a deployment controller, automatic historical-tag resolver or online
downgrade mechanism. The old historical-profile/key/ownership constraints still
apply. Two voters cannot tolerate stopping one voter. Rolling upgrades require
quorum and may have brief leader-transfer/snapshot latency. Large future schema
rewrites may require a different staged migration adapter and cannot be promised
online simply by adding a contract number.


## Admission and leadership fences

Peer probes run outside the cancellable control lease. Before submission, the
leader reacquires that lease, barriers, and revalidates the generation, durable
contract and complete membership. A synchronous Raft state observer fences the
final enqueue against a leadership change; merely comparing terms before a
network call is insufficient. The integration explicitly uses unbuffered apply
submission and holds the generation guard only through the bounded enqueue,
never while waiting for commitment. This relies on the pinned HashiCorp observer
filter running synchronously on state transitions and is regression-tested.

If a caller times out after submission, the outcome may already be committed.
Admission remains serialized until that future resolves; waiting callers can
cancel. Inspect status and reuse the exact transition tuple on retry. Completed
transitions retain their target and membership tuple, so a changed target is an
error even when the ID and epoch match.

Operator mutations record verified actor, granting policy, action and transition
before admission, plus an outcome event afterwards. Admission audit failure
refuses the mutation. A failed outcome audit never retries an already submitted
mutation: it emits a warning. Configure local audit alongside Raft audit to retain
outcome evidence when a successful leadership transfer removes this node's
ability to append to the Raft sink. Explicitly disabled audit sinks retain the
existing deployment behavior.

```mermaid
flowchart LR
  O[Operator CLI] --> T[Typed upgrade service]
  T --> A[Certificate, role and action policy]
  A --> U[Audit admission]
  U --> C[Leader control adapter]
  C --> P[Bounded peer probes]
  C --> F[Leadership generation fence]
  F --> R[Raft log]
  W[Ordinary writes] --> A[Omit work audience below contract 6]
  A --> G[Existing contract gate]
  G --> F
  R --> S[Deterministic contract state machine: 1 to 2 to 3 to 4]
  S --> B[Atomic storage adapter: schema, backfill and watermark]
```

```mermaid
stateDiagram-v2
  [*] --> Active
  Active --> Probing: prepare request
  Probing --> Active: timeout, stale leadership or member mismatch
  Probing --> Prepared: fenced replicated preparation
  Prepared --> Prepared: membership changes refused
  Prepared --> Active: exact abort
  Prepared --> Activated: all configured members durably prepared
  Activated --> Activated: exact finalize retry
  Activated --> [*]
```

## Automatic transition eligibility

Automatic eligibility is an explicit reviewed catalogue, separate from the readable
contract set. The reviewed edges are 1 → 2, 2 → 3 and 3 → 4; a cluster on 1 completes
them in order. Upgrade status advertises
`automatic_targets` and `automatic_ready`; missing fields from older binaries mean
not ready. The node lifecycle supplies readiness only after startup, outside restore
mode, and clears it before shutdown. The node starts its automatic controller only after startup completes.

A plan requires every configured member (including non-voters) to advertise the
capability, be ready, and have applied the leader's observed FSM watermark. Plans
carry a leadership-generation, complete-membership and durable-state fence; applying
one rechecks that fence and member readiness through the existing control adapter.
Preparation and finalization remain the existing replicated operations.

Automatic IDs use the reserved `auto-contract-v1-` namespace with the source, target
and epoch. External preparation cannot use it. An automatic preparation resumes by
its exact persisted tuple; manual preparations are never taken over. An abort's
existing completed record holds automatic activation of that target durably. To
resume after an abort, an operator completes a normal manual prepare/finalize with
a fresh ID and the current epoch. No new recovery store or configuration mode exists.

## Automatic coordinator

Every node hosts a dormant controller; only ready leaders plan transitions. It
polls every five seconds and requires the same leadership/membership/state fence
for thirty seconds before each phase. Failure or a changed fence resets that
interval. The mutation adapter rechecks readiness before committing. Catch-up is
measured against the plan watermark so the audit record itself cannot continually
move the target ahead of followers.

The controller reuses upgrade audit admission/outcome records with actor
`cluster:<node-id>` and code-defined authority `automatic-contract-1-to-2`,
`automatic-contract-2-to-3` or `automatic-contract-3-to-4`, matching the selected edge. It cannot
be invoked through an RPC or tool, supplies no operator certificate, and changes
only the reviewed transition selected from current durable state. An admission
failure blocks mutation. A failed response or outcome audit is followed by a fresh
state read, never a blind retry. Shutdown clears readiness, cancels and joins the
loop before closing the audit log or store. Restore mode never starts it.

`TestRollingAutomaticUpgrade` runs genuine pre-automatic contract-2 and candidate
binaries. It proves that data compatibility without readiness blocks automation,
then exercises offline members, upgraded leaders, persisted preparation through
snapshot/restart, automatic finalization and new-contract writes. The existing
contract-1 mixed-binary test remains in CI. Node tests separately exercise the
controller's fixed stabilization period, audit boundary, restore mode and lifecycle.

## Contract 9: exposed actions

Contract 9 (`lobslaw-data-v9-exposed-actions`) admits `BotRecord.exposed_actions`
(field 19). The 8 → 9 migration adds no bucket or backfill. Activation is manual;
install compatible binaries everywhere before preparing and finalising target 9.
Below 9, ordinary writes clear this field before proposal/forwarding and strict
raw-entry/archive validation refuses it. Reapply the desired setting after
activation; empty or unknown values default to approval. Contract-8 exposure
metadata and the private-data rule retain their existing behaviour.

CI builds the genuine contract-8 baseline at `b8c5f1a37ed55a10686cf7af24c882bfa866b745`
and runs `TestRollingExposedActions` against the candidate, including mixed
leaders, omission before activation, prepared restart fencing, snapshot catch-up,
and replicated setting readback after activation and restart.

### Contract 10: delegated work restrictions

`lobslaw-data-v10-work-restrictions` adds optional owner-managed edge ceilings and
runner-owned restrictions on work records. It is a manual 9 → 10 transition with
no new bucket or backfill. Before activation, candidate binaries clear unsupported
fields on ordinary writes and reject them on strict raw/archive validation.
Reapply edge settings after activation. The CI rolling rehearsal uses pinned
contract-9 baseline `148f436fb1a5100474ae4f91c8dfd4dbe021321b`, covering omission
before activation and retained restrictions after member restarts and snapshots.

### Contract 11: review state

`lobslaw-data-v11-review-state` adds five encrypted buckets and `LogEntry` payloads
for review responsibilities, observations, receipts and decisions. It is a manual
10 → 11 transition that creates the buckets and backfills nothing. Before
activation candidate binaries refuse every review write with a clear error, never
clear it, and refuse to open or restore a below-11 database that holds the
buckets. After activating 11, retry refused writes. The CI rolling rehearsal uses
pinned contract-10 baseline `e9c370ce5cd3222ad574e2fec6d16647e592d416`
(`TestRollingReviewState`), covering mixed leaders, refusal before activation,
snapshot catch-up, and readback of the observation and receipt after activation
and member restarts.

### Contract 12: review retirement bound

`lobslaw-data-v12-review-retirement` bounds how many responsibility IDs one owner can
retire. It is a manual 11 → 12 transition that adds one encrypted bucket,
`review_retired_counts`, and backfills it from the retired bucket during activation, so
retirements made under 11 count. It adds no log payload or field: below 12 the FSM writes
no count and checks no bound, which is exactly contract 11's behaviour, and from 12 it counts
every delete and refuses a create at `MaxReviewRetiredPerOwner`. Refused creates are
definite errors; delete is never refused. Install compatible binaries on every member
before preparing target 12, because members that do not report support block the
transition. The CI rolling rehearsal uses pinned contract-11 baseline
`eeca43ad669b26899a12af24864a86555e85bf37` (`TestRollingReviewRetirement`): a mixed
cluster retires past the bound under 11 with nothing refused or counted, snapshot
catch-up, activation of 12, then identical backfilled counts on every member, a refused
create, an allowed delete and other owners unaffected, again after member restarts.

### Contract 14: review history

`lobslaw-data-v14-review-history` adds the per-pull-request head index (`review_pr_heads`), mode
history (`review_mode_history`) and post intents (`review_posts`), all written only inside FSM apply.
It is a manual 13 → 14 transition. It admits one log payload (the post intent) and one receipt
field (`round`), both refused before proposal below 14, and otherwise changes apply only: below 14
the FSM writes no index entry and no history, which is exactly contract 13's behaviour. Activation
backfills the head index from existing markers and seeds mode history from each live
responsibility's latest recorded change. Install compatible binaries on every member before
preparing target 14, because members that do not report support block the transition. The CI
rolling rehearsal uses pinned contract-13 baseline `87d4f58e82f3a2836cc720fae2874c016bb9734c`
(`TestRollingReviewHistory` / `LOBSLAW_REVIEW_HISTORY_BASELINE`): a mixed cluster writes a cutover and
a completed head under 13 with nothing indexed, a post intent is refused, snapshot catch-up, activation
of 14, then the same backfilled index and seeded history on every member, new entries, a posted
intent, and the same readback again after member restarts.


### Contract 15: task restart

`lobslaw-data-v15-task-restart` is a manual 14 → 15 transition with no new
buckets or backfill. It enables the atomic task/inbox restart and claim command,
task restart history, and per-restart review receipt keys. Before activation,
both proposal and replica validation refuse commands that use these semantics.
The CI `TestRollingTaskRestart` rehearsal uses contract-14 baseline
`b8b66c9947e4d5a9080ebc756c4a45f0f701f4e0` (`LOBSLAW_TASK_RESTART_BASELINE`).
It seeds a failed linked task in a mixed cluster, verifies pre-activation
refusal, exercises snapshot catch-up and the membership fence, and verifies
the same task and inbox records with preserved receipts on each node after
activation and process restart.

### Delegation timeouts

Delegation timeouts reuse `BotInboxItem.claim_expires_at` and
`TaskApprovalRecord.claim_expires_at`. Older workers already honor the
replicated timestamps when checking claim expiry. Existing entries replay
with their original timestamps. The field encodings, Raft commands and
apply logic stay the same, so the settings require no contract transition.
An older approval leader still issues 15-minute task leases. Upgraded workers
cap execution against the returned expiry until an upgraded, configured
leader can issue a longer lease.


### Contract 16 (conditional session writes)

`lobslaw-data-v16-session-cas` is a manual 15 → 16 transition without new
buckets or a backfill. It admits `SessionAppendRecord.expected_session` (field 4).
Install a compatible binary on every member before preparing and finalizing.
While 15 is active, upgraded nodes continue appending and editing with the
old log shape and pause durable summary folds. Existing summaries still replay.
Proposal and replica validation reject the new field while 15 is active.

At 16, the FSM compares the expected index, including its creation timestamp
and summary watermark, in the same transaction as the index and transcript
write. A stale snapshot is a conflict and advances the replay watermark with
no transcript change. An unguarded append committed across the activation
boundary also returns a conflict. Older binaries cannot open the activated
format.


The `conditional-session-upgrade` CI job runs
`TestRollingConditionalSessionWrites` against the contract-15 baseline at
`a3a04eeced050fe729780fa86fea3a7a72ff1e47`. It verifies the old append shape
under the new leader before activation, proposal refusal for the new field,
snapshot catch-up, the membership fence, and conditional writes after
activation. The old binary refuses the activated format.

```sh
LOBSLAW_SESSION_CAS_BASELINE=/tmp/lobslaw-contract-15.test go test -p 1 -parallel 1 -run '^TestRollingConditionalSessionWrites$' ./internal/memory
```

### Contract 17 (local-only work)

`lobslaw-data-v17-local-only` is a manual 16 → 17 transition without new
buckets or a backfill. It admits `WorkRestrictions.local_only` (field 3).
Contract 17 covers storage only: it lets the cluster keep and carry the bit,
and compute enforces it. Treat restricted work as local only once every
executor runs a build with local-only routing. An older binary would rebuild restrictions without the field and
drop the requirement, so install a compatible binary on every member before
preparing and finalizing. While 16 is active, proposal validation, replica
validation, archive import and share validation all reject the field, and
nothing may store it until 17 is active. A forwarding producer likewise
refuses local-only entries before forwarding, so no strip can silently drop the
requirement in flight. Archives written by this build use manifest schema 3,
which older builds refuse to import, so a contract-17 archive cannot reach an
older leader or an older cluster.
The `local-only-upgrade` CI job runs `TestRollingLocalOnly` against the
contract-16 baseline at `ef2932a21c9d9d54886494ef9d3ace22641aacf1`. It verifies
the old work shape under the new leader before activation, proposal refusal
for the new field, snapshot catch-up, the membership fence, and local-only
work after activation. The old binary refuses the activated format.

```sh
LOBSLAW_LOCAL_ONLY_BASELINE=/tmp/lobslaw-contract-16.test go test -p 1 -parallel 1 -run '^TestRollingLocalOnly$' ./internal/memory
```

### Contract 18 (hearth local-only)

`lobslaw-data-v18-hearth-local-only` is a manual 17 → 18 transition without
new buckets or a backfill. It admits local-only hearth report versions: a
report posted from a local-only turn stores `Version.LocalOnly` on its artifact
version so chat can refuse to discuss it. Contract 18 is a capability gate
rather than a schema change; the flag travels inside hearth's own replicated
state, opaque to the memory log. An older binary at contract 17 would rebuild
hearth versions without the flag and silently drop it, so treat restricted
deliveries as safe only once every member runs a build that preserves them.

Install a compatible binary on every member before preparing and finalizing.
While 17 is active the hearth submit, schedule and delivery paths refuse
local-only requests with a "data contract 18" message and persist nothing, so
no local-only delivery can reach a store that older builds cannot protect.
Plain jobs never touch the gate unless their worker escalates to local-only.
Worker escalation is saved separately from the accepted job input and applies to
every outcome. Restricted outcomes wait in the worker inbox until contract 18;
revise, handoff and retry retain the restriction. Transient progress stays in
memory and needs no contract gate. Known local-only commitments are refused
before running the agent below 18. Existing restricted reminders are also refused
below 18: neither unflagged Hearth storage nor a non-local notification fallback
is safe. Recreate refused one-shot commitments after upgrading.

Earlier deliveries already stored at contract 17 are not retroactively marked
local-only; treat them as unrestricted and re-send or restrict going forward.

### Contract 19 (session execution floor)

`lobslaw-data-v19-session-floor` is a manual 18 → 19 transition without new
buckets or a backfill. `Continuation.routing_min_trust_tier` (field 22),
`SessionRecord.local_only` (field 15) and `SessionRecord.routing_floor` (field 16)
require contract 19, so replicas
cannot silently drop persisted execution restrictions. The session floor ratchets
on append and survives folding and retention until Forget deletes the session;
summary and title generation restore it from the loaded snapshot.

Clusters already at contract 17 or 18 refuse session appends, direct session
writes and saved continuations carrying these fields until 19 is active,
including archive and share payloads. Older readers may retain unknown bytes
but cannot enforce the floor when compacting retained text. Work restrictions
remain gated at 17; RPC-only `RunTurnRequest.routing_min_trust_tier` and
`RunTurnResponse.routing_min_trust_tier` carry routing metadata.

Use `cluster upgrade status`, then manual `prepare` and `finalize` with
`--target 19` after every member advertises support. A cluster at 17 must first
complete the 18 transition. Contract 19 is not an automatic target.
