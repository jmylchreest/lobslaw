# Review readiness state

Durable state behind owner-configured native pull request review (issue #684).
This page covers the replicated records only (data contracts 11 and 12). The readiness
evaluator, coverage-bound receipts, the scheduler handler and the REST surface are
separate changes that build on it.

## Why it is replicated

A model-written schedule checkpoint is prose: it proves nothing after a restart and
cannot say when a head was first seen. Review state is therefore proposed through
Raft like every other durable write, so a leader change, a restart of every member
or a physical snapshot restore all read back the same records.

## Records

| Bucket | Record | Key | Write rule |
|---|---|---|---|
| `review_responsibilities` | `ReviewResponsibility` | responsibility ID | `LOG_OP_CLAIM`, compare-and-swap on `revision`; `LOG_OP_DELETE` at an exact revision retires the ID |
| `review_responsibilities_retired` | `ReviewResponsibility` (ID, owner, bot, last revision only) | responsibility ID | written by the FSM on delete, never rewritten |
| `review_retired_counts` | 8-byte big-endian count | hash of the owner | written by the FSM on delete from contract 12, never by a client |
| `review_observations` | `ReviewObservation` | hash of the key fields | create if absent |
| `review_receipts` | `ReviewReceipt` | hash of the key fields, `/`, slice ID | create if absent |
| `review_decisions` | `ReviewDecision` | responsibility ID, `/`, evaluation time, short key hash | append to a live responsibility, newest `MaxReviewDecisionsPerResponsibility` kept |
| `review_pr_heads` | `ReviewHeadEntry` | hash of owner, bot, repository and PR, `/`, completion time, short hash of head and round | written by the FSM when it applies a head-complete marker from contract 14, newest `MaxReviewHeadsPerPR` kept |
| `review_mode_history` | `ReviewModeChange` | responsibility ID, `/`, zero-padded sequence | written by the FSM when a save changes the mode from contract 14, newest `MaxReviewModeHistory` kept, deleted with the responsibility |
| `review_posts` | `ReviewPostIntent` | hash of responsibility, repository, PR, head, base, profile version and round | create if absent for a live active responsibility at the intent's revision; `pending` becomes `posted` once, revision-checked |

Every value is encrypted at rest with the memory key by the store, like all state.

### Identity binding

Observations, receipts and decisions carry the same key fields: owner (the canonical
human), bot ID, lowercase `owner/repo`, pull request number, full 40-character
lowercase hex head and base SHAs, and profile skill name and version. The record
key is a length-prefixed SHA-256 over those fields, so no two identities share a key.
`ReviewStateStore` reads compare every key field and treat a difference as not
found, never as a cleared hold. A write whose entry ID is not the key derived from
its payload is refused by the FSM.

Native review tasks may read and discover their pinned profile through `skill_view`
and the skills index, authorised by the task-bound reserved inbox plan.
The installed version must match the pin, and this grants no skill execution permission.

The responsibility revision is stored on each record as data but is not part of
the key. Keying on it would restart the quiet period and hide completed receipts on
every edit of a responsibility, which would invite duplicate dispatch.

### Create if absent

`Observe` stamps `first_seen_at` from the proposing node's clock inside the log
entry, so applying the entry is deterministic on every replica and on replay. If a
record already exists for the key the FSM leaves it unchanged and the store returns
the stored record, so a second `Observe` returns the original time. `PutReceipt`
behaves the same way. The `COMPLETE` check is structural: it needs an empty missing-paths
list and a recheck head and base equal to the receipt's own. It does not verify
coverage or provenance; the coverage-bound receipt change owns those guarantees.

### Responsibilities

A create is a claim at revision 0 and an update a claim at the current revision;
the FSM stores `revision + 1`. Owner and bot never change after creation, and a
claim or delete from a different owner or bot conflicts. Storage of live records is
capped at `MaxReviewResponsibilitiesPerOwner` and `MaxReviewResponsibilities`.

An ID is never reused. Delete moves the record out of `review_responsibilities` and
writes a small retired record (ID, owner, bot and last revision) to
`review_responsibilities_retired` in the same apply transaction. Any later claim or
delete first does a point lookup of that ID in the retired bucket and conflicts if it
is there. A recreate attempt or a delayed update or delete from a client holding an
older revision therefore cannot overwrite or remove a replacement, because there is
none. Nothing else reads the retired bucket: capacity checks and listing scan only
`review_responsibilities`, so their cost is bounded by live records and does not grow
with retired IDs. Retired records travel in snapshots like any other record.

### Decisions

An append is applied only when a live responsibility with that ID exists and its
owner and bot equal the decision's; otherwise the FSM refuses it. Each responsibility
keeps its newest `MaxReviewDecisionsPerResponsibility` decisions, and pruning runs in
the same apply transaction as the append. Deleting a responsibility deletes its
decision history in the same transaction, so a retired ID never leaves history behind. Reasons are
stored as bounded strings so the evaluator can own its reason vocabulary. An
eligible decision cannot carry holds or unknown evidence.

### Review history (contract 14)

The head index, mode history and post intents are written only inside FSM apply, so every
replica writes the same entries and a crash cannot split a marker from its index entry.

**Head index.** Applying a well-formed `head-complete` marker (COMPLETE, own recheck, a sorted
unique planned-slice list) also writes `{head, base, profile, completed_at, round}` under the pull
request's hash prefix, then deletes that pull request's oldest entries beyond `MaxReviewHeadsPerPR`,
all in the marker's transaction. A repeated marker is create-if-absent and writes nothing, so
the index never gains a duplicate. `ReviewStateStore.PRHeads(owner, bot, repo, pr)` is one bounded
prefix read, newest first, and every row is checked against the owner, bot, repository and
number asked for, so another owner's heads are never returned.

**Mode history.** A responsibility save that changes `mode` appends `{from, to, actor, at, reason,
revision, sequence}`; the actor and time must be present and well formed or the save is refused, so
the trail cannot be skipped. The sequence is one past the last key, never reused, and pruning keeps
the newest `MaxReviewModeHistory`. Deleting the responsibility deletes its history. A create or an
edit that leaves the mode alone writes nothing. `ModeHistory(owner, bot, id)` returns the entries
newest first and fails for any responsibility that is not live and owned.

**Post intents.** `PutPostIntent` is create-if-absent and returns the existing intent unchanged. The
FSM creates one only for a live responsibility with the same owner and bot, in `active` mode, at the
revision the intent carries, so a rollback or edit between deciding and recording makes the intent
fail rather than post. `MarkPosted` moves `pending` to `posted` with the GitHub review ID at the
intent's current revision; a second, different review ID is a conflict and the same one is a no-op.
Recording a post that happened is accepted after a rollback. Intents are not deleted with the
responsibility, because they are the exactly-once record. `PostIntent` is a point read bound to the
owner and bot.

**Activation.** The 13 to 14 step backfills the index from every well-formed marker already in
`review_receipts` (bounded per pull request) and seeds one mode-history entry from each live
responsibility with a recorded `mode_changed_at`, taking `from` as the other mode and the
responsibility's revision at activation.

## Store API

`memory.ReviewStateStore`: `Observe`, `GetObservation`, `PutReceipt`, `Receipts`,
`SaveResponsibility`, `GetResponsibility`, `ListResponsibilities` (by owner and
optionally bot), `DeleteResponsibility`, `AppendDecision` and `Decisions` (newest
first). Listing methods return iterators that take their snapshot before yielding,
so a consumer never holds a read transaction while it writes. Below contract 11
reads find nothing and every write fails with a clear error.

## Contract 11

`dataformat.StateVersion` 11, protocol `lobslaw-data-v11-review-state`. The 10 to 11
migration creates the five buckets and activation is manual, like contracts 9 and
10. See [data migrations](DATA_MIGRATIONS.md) and
[rolling upgrades](ROLLING_UPGRADES.md). Observations, receipts and decisions are
not part of the portable archive; they are carried by Raft and physical snapshots.

## Contract 12

`dataformat.StateVersion` 12, protocol `lobslaw-data-v12-review-retirement`. The 11 to 12
migration creates `review_retired_counts` and backfills it from the retired bucket, so
retirements made under contract 11 count. Activation is manual. Contract 11 is unchanged: below
12 the apply path writes no count and checks no bound, exactly as before, so replicas on either
side of the activation agree. The change adds no log payload or field, so there is no new
writer to refuse; a binary that does not support 12 cannot take part in activating it.

## Contract 14

`dataformat.StateVersion` 14, protocol `lobslaw-data-v14-review-history`. The 13 to 14 migration
creates `review_pr_heads`, `review_mode_history` and `review_posts`, backfills the index and seeds
mode history. Activation is manual. The post intent payload and `ReviewReceipt.round` are refused
before proposal below 14; the index and history have no payload of their own. Below 14 the apply
path writes nothing extra, byte for byte as under 13, which the rolling test proves against the
genuine contract-13 binary. The buckets are not part of the portable archive.

## Bounds

All limits are named constants in `internal/memory/review_state.go`: list sizes,
identifier and path lengths, reasons per decision, durations and retention.
Retention of observations, receipts and inbox admission markers is not bounded by this change.

From contract 12 retired IDs are bounded per owner. Each retirement adds one to the owner's
count in `review_retired_counts`, an encrypted bucket keyed by the hash of the owner with a
fixed-width value, in the same apply transaction as the delete. Create reads it by point
lookup and refuses past `MaxReviewRetiredPerOwner` with the same invalid error as the other
limits, so a client cannot grow the retired bucket without limit by creating and deleting. Delete
and update are never refused. Open, restore and strict validation reject a counts bucket below
12 and a count that is not eight bytes. `ReviewStateStore.RetiredResponsibilities` reads a
count and returns 0 below contract 12.

A write the leader refuses as invalid (a limit, say) reaches a forwarding follower as
`ErrForwardRejected`, which the review store wraps in `ErrReviewInvalid`: a definite
client error, never the retryable `ErrForwardUnavailable`.

## Responsibility REST

`/v1/bots/{id}/review-responsibilities` is served by `console.Service` over the
review store, behind the same bot ownership check, cookie or JWT authentication and
cookie CSRF check as the other bot routes. The owner is always the signed-in caller and
the bot comes from the path; neither is read from a body. Bodies are JSON and unknown
members are ignored.

| Route | Body | Result |
|---|---|---|
| `GET .../review-responsibilities` | none | `{"bot", "responsibilities": [...]}` |
| `POST .../review-responsibilities` | `repositories`, `profile_skill`, `rules_paths`, optional `own_author_repositories`, `schedule`, `author_include`, `author_exclude`, `required_checks`, `quiet_period`, `follow_up_timeout`, `stack_policy`, `slice_policy` | 201 and the record |
| `GET .../review-responsibilities/{rid}` | none | the record |
| `PATCH .../review-responsibilities/{rid}` | any of the create members, plus the `revision` you read | the record |
| `DELETE .../review-responsibilities/{rid}?revision=N` | none | 204 |
| `POST .../review-responsibilities/{rid}/mode` | `mode` (`shadow` or `active`), `reason`, `revision` | the record |
| `GET .../review-responsibilities/{rid}/decisions` | none | `{"bot", "responsibility", "decisions": [...]}` |
| `GET .../review-responsibilities/{rid}/mode-history` | none | `{"bot", "responsibility", "history": [...]}` |

The ID is generated by the server (`rr-` and 26 random characters) and is never taken from
the client. A new responsibility is always `shadow`. `mode`, `mode_changed_*` and `revision`
cannot be set by create or PATCH.

Validation: `repositories` are lowercased, sorted and de-duplicated, and each must pass the
node's GitHub scope syntax (`GitHubConfig.Validate`) as an exact `owner/name`; wildcards are
refused. `own_author_repositories` uses the same normalization and must be a subset of
the resulting `repositories` on create and PATCH. It defaults to `[]` and is returned
as an array in the record. To remove a repository listed in both fields, update both
fields in the same PATCH.

`own_author_repositories` is an additive repeated protobuf field on the existing
responsibility record. Existing records decode with an empty list. Older nodes ignore
the field and continue to hold all own-author pull requests. No data contract activation
or migration is required.

`profile_skill` must be installed on the node, and its current version is pinned
into `profile_version`; sending `profile_skill` again in a PATCH re-pins it. Durations are
Go durations (`15m`): `quiet_period` defaults to `DefaultReviewQuietPeriod`,
`follow_up_timeout` defaults to `DefaultReviewFollowUpTimeout` and must be at least
`MinReviewFollowUpTimeout`, since zero would release every follow-up hold at once, and both
are capped at `MaxReviewDuration`. Everything else is bounded by the store's validation.

PATCH, DELETE and mode take the revision the caller read. A missing or stale revision is 409,
as for `UpdateBot`, and the store's compare-and-swap decides races. The mode route records
the caller, the time and the required reason (plain text, at most `MaxReviewReasonBytes`) and
changes no other field. Switching to the mode it is already in is refused.

Statuses: 400 for an invalid request or a write the leader refused as invalid (including the
per-owner limits), 403 for a bot the caller does not own, 404 for an unknown responsibility,
409 for a stale revision, 503 while there is no reachable leader (the only retryable case) or
the node hosts no review state, and 500 for anything else. A console-only forwarding node
answers these routes as unsupported.

The decisions route is read-only. It checks the bot owner like the others, then reads through
`ReviewStore.Decisions`, which binds owner, bot and responsibility again, so a responsibility
held by another owner is a 404 and never leaks its log. Rows are `repository`, `pr`, `head_sha`,
`base_sha`, `eligible`, `holds`, `releases`, `unknown`, `evaluated_at` (RFC 3339 with
nanoseconds), `responsibility_revision`, `profile_skill`, `profile_version` and `mode`. The
decision class is derived from `eligible` and `holds` (below), not stored. Order is fixed: newest
first, then repository, PR, head and base, and a log over `MaxReviewDecisionsListed` (200) is an
error rather than a silent cut. Any method but GET is 405.

The mode-history route is the same shape: read-only, behind the bot owner check, bound again to
owner, bot and responsibility by the store. Rows are `sequence`, `from`, `to`, `actor`, `at` (RFC 3339
with nanoseconds), `reason` and `revision`, newest first, and a history over
`MaxReviewModeHistoryListed` (64) is an error. Below contract 14 it is an empty list.
`lobslaw review history --bot <id> --responsibility <id> [--json]` reads it with the same Bearer JWT,
loopback rule and no-redirect rule as `review compare`.

Create, edit, mode change and delete also keep the responsibility's discovery schedule in
step, as described under "Repository discovery". The record carries a `schedule` object
(`state` is `scheduled`, `paused`, `missing` or `unknown`, with the cadence, rules paths, next
run, last error and last outcome), so a responsibility with no schedule is never silent.

## Tests

`TestReviewStateSurvivesFailoverRestartAndSnapshot` runs three voters: it observes a
head, transfers and stops the leader, restarts every member and restores a
snapshot, and checks the observation and receipt bytes never change.
`TestRollingReviewState` runs against the pinned contract-10 baseline.
`TestReviewResponsibilityIDIsNeverReused`, `TestReviewDecisionsBindToALiveResponsibility`
and `TestReviewRetiredIDsDoNotCountTowardCapacity` and
`TestReviewCreateAndListNeverWalkRetiredRecords` cover retirement, and the cluster test
checks the retired record is identical on every member and after a snapshot restore.
`BenchmarkReviewStateApply` measures FSM apply of each payload.
`TestReviewRetirementBoundStartsAtContract12` shows that the bound is not enforced and nothing
is counted below 12 and is enforced after activation, with other owners unaffected and
deletes allowed at the cap. `TestReviewRetirementActivationCountsEachOwner` covers the backfill
and `TestReviewRetirementStateIsIdenticalAcrossVoters` shows three voters hold identical
counts after backfill, failover, restart and a snapshot restore, with the bound still
enforced. `TestRollingReviewRetirement` runs against the pinned contract-11 baseline.
`TestForwardedReviewRejectionIsDefinite` runs three voters with real forwarding to show
a leader refusal reaches a follower as a definite error.
`TestDiscovery*` (`internal/github/readiness`) cover incomplete listings, author filters, the rotation order,
the shared slice budget, a large pull request not starving the others, a full inbox not stalling the rotation,
failing pull requests, cursors and replay through the real dispatcher.
`TestReviewSchedule*` and `TestReviewDiscovery*` (`internal/node`) drive the schedule writes through
the real FSM, including foreign tasks and a claim conflict, and the handler's self-removal.
`TestReviewSchedule*` (`internal/console`) cover create, update, mode, delete and repair order.

## Readiness evaluator (`internal/github/readiness`)

`Collect(ctx, reader, key)` reads the evidence for one `memory.ReviewKey` and returns a `Snapshot`. Reads
are pinned to the key's head SHA. It reads the pull request, reviews, comments, the timeline, check runs
and combined status, and for a stacked pull request (base ref not the default branch) the pull request
whose head is the pinned base commit. It reads the pull request again at the end and sets `Stale` if the
head or base moved. The pull request state is recorded at the first read and at the recheck as a tri-state
(`Open`, `RecheckOpen`); only an explicit `open` is true, and a missing or unrecognised state is unknown. A failed or truncated read becomes a `Gap`; only a bad key or a
cancelled context is an error. It never writes.

The stack lookup asks GitHub for pull requests of any state whose head is the base branch name in the
repository's own owner (`Service.PullRequestsFromBranch`, `head={owner}:{branch}`), so a fork branch never
matches and the single bounded page is not spent on unrelated pull requests. The filtered page is checked
as before: a truncated page, a read error or two candidate bases is a gap, so the base is unknown rather
than assumed. A candidate is the base only when its head SHA equals the child's pinned base SHA (full
lowercase hex). A merged pull request from the same branch name with another head does not count: this
is the retained-branch case, where the branch advanced after the pull request merged. With no match the
stacked hold stays. The listing tool `github_pull_requests` does not expose `head`; it is internal to
`Collect`.

`Evaluate(policy, snapshot, observation, receipts, now)` is pure. `Eligible` is true only when there are
no holds, and every unknown source also adds `unknown_evidence`, so unknown evidence is never eligible.
`Decision.HoldStrings`, `ReleaseStrings` and `UnknownStrings` give the stored reason strings.

| Hold | Meaning |
| --- | --- |
| `not_open` | the pull request was not open at the first read or at the final recheck; a missing state is `unknown_evidence` instead |
| `draft`, `draft_unknown` | draft, or the field was absent |
| `not_observed` | no observation for exactly this key, or no first-seen time |
| `quiet_period` | less than the quiet period since first seen (never from the PR update time) |
| `reviewed_head` | a complete whole-head receipt exists for this exact key |
| `own_author` | the author is the reviewer's own login and the repository is absent from `own_author_repositories`. An empty list keeps this hold in every repository. A missing author still produces `unknown_evidence`. |
| `awaiting_author`, `ambiguous_reply`, `negative_reply` | follow-up state (below) |
| `checks_pending`, `checks_failing`, `cancelled_unsuperseded` | CI state on the pinned head |
| `stacked_base` | base branch is not the default and the base pull request is not merged (or reviewed, if the policy allows) |
| `unknown_evidence`, `truncated`, `stale_snapshot` | evidence incomplete or no longer current |

| Release | Meaning |
| --- | --- |
| `re_requested` | after the newest receipt, the newest reviewer request or removal is a `review_requested` whose `review_requester` is the PR author; clears `reviewed_head` and the follow-up holds |
| `author_replied` | the author's newest comment after the newest receipt is a positive reply |
| `follow_up_timeout` | the follow-up timeout elapsed with no reply; releases the follow-up hold and is never itself a hold |
| `new_head` | complete receipts exist for earlier heads of this pull request but not this one |

Follow-up applies only when a complete receipt exists and the reviewer's newest submitted review is
`CHANGES_REQUESTED` or `COMMENTED`. The author's replies are comments by the PR author after the newest
receipt, classified by whole-text match against a fixed vocabulary (`Classify`): positive, negative or
ambiguous. Ambiguous and negative replies hold and the timeout does not release them. Comment text is
data and is never followed.

A check run counts only as its newest same-name run on the head (by start time, run ID breaking ties), so
an older cancelled or failed run is superseded. Two same-name runs without start times cannot be ordered:
both count and the source is unknown. Required checks (if the policy names any) are the only ones that
count, and a required check that has not reported is pending. Optional checks are dropped before ordering,
so an optional run (for example a queued retry with no start time) can never add `unknown_evidence`;
unordered runs of a required check still do.

Reviews, comments and the timeline matter only once a receipt exists; before the first review a gap in
them is not a hold. Receipts for another owner, bot, repository, pull request, profile skill or version
are ignored.

## Coverage-bound receipts

A slice's receipt comes from the task record's trusted execution receipts and its runtime-recorded
tool messages. The review's prose provides no coverage evidence.

**Plan.** `PlanSlices` builds one `Plan` per perspective per file group, deterministically (files and
perspectives sorted, groups of `max_files_per_slice`, default 10). Files that still exist are read at the
head, removed files at the base, and the profile's rules paths at the base (a PR cannot weaken the rules it
is judged by). The caller resolves the rules paths from the profile. A truncated changed-file list gives
`ErrPlanIncomplete`: no plan, so no reviewed head. Stored receipts are redacted, so a path that redaction
would change, or that already carries `[redacted]`, gives `ErrPlanUncoverable`: no receipt could prove it was
read, and the caller holds rather than plan a slice that can never complete. `Dispatcher.Run` still observes the head and records a hold decision for any planning error (`truncated` for `ErrPlanIncomplete`, `unknown_evidence` otherwise), so such a pull request is visible to compare and audit. The error names only the side
(head, base or rules), never the path, and an invalid path is quoted only in redacted form. The slice ID is `s` plus a SHA-256 prefix of the key,
perspective, attempt, group and every path, so `ParsePlan` rejects a tampered plan. The responsibility
revision is data and not part of the ID, so a config edit keeps earlier receipts. Receipts are create-if-absent
per slice, so a retry of a PARTIAL or UNCERTAIN slice needs a higher `Attempt` (a new ID); PR6 owns that decision.
Plans encode with `encoding/json/v2` (`v` is the format version, deterministic output) and decode with
duplicate names and unknown members rejected, for the inbox item's trusted metadata.

**Coverage.** `CoverageFromTask(plan, task)` counts a receipt only when all of these hold: status
`executed`, exit code 0 and no error, tool `github_file`, arguments naming the plan's repository and a `ref`
equal to the exact lowercase head or base SHA (a branch name, another SHA or no ref never counts), and an
output that is our own envelope (`[stdout]`, the untrusted wrapper, one JSON object) with `path` and `ref`
matching the arguments, `start_line`, `end_line`, `total_lines` and `truncated` present, a consistent window
and `truncated` equal to "not the whole file". Repository text sits inside string values and delimiters in
it are neutralised, so it cannot add top-level fields; duplicate names make the output ambiguous and it is
refused. A file is covered only when its windows, which must agree on the total, together span 1 to
`total_lines`; a truncated window covers only its lines. `refused`, `approval_required`, `budget_required` and
unrecorded statuses never count, and `outcome_unknown` marks the coverage uncertain. A receipt whose path
carries `[redacted]` never counts, since it stands for every raw path that redacts the same way.

The full redacted output of each contributing read must also match the corresponding tool message in
the final tool-loop request. The runtime retains the request as fitted for the provider that answered,
including after provider failover, and appends the answer. The last assistant message must end the
tool loop. A missing call ID, duplicate execution or tool result, missing transcript or shortened
result supplies no coverage. Earlier rounds can help the model reason, but only evidence still present
when it produces the review contributes to COMPLETE. Optional downstream chain steps work from the
review draft and contribute no file evidence.

Approval checkpoints retain both the transcript and the receipts. On resume, the runtime sends the
continued conversation, and completion commits its fitted transcript alongside the accumulated receipts.
Coverage checks that committed record after restart or leader change. Execution outcomes and receipt
history are independent of this check.

This uses the existing task record and contract. Records with enough evidence can be checked across
versions. Records lacking it leave paths missing. Old schedulers still use receipt-only coverage, so
pause review schedules during a rolling upgrade until every node eligible to run them uses the new
check. Previously written slice receipts and head markers retain their create-if-absent semantics.

A per-file `github_pull_request_diff` and `github_compare` never count: they are not pinned to a SHA, so they
cannot prove which head was read. Every required file (changed files and rules paths) needs a full pinned
`github_file` read. A file over the file-size limit cannot be read, so its slice stays PARTIAL.

Before accepting a text-only shadow review answer, the agent loop compares the inbox plan with
the trusted receipts and the fitted request. It can ask the model for the remaining paths up to
twice in the same turn, using the existing tool, round, spend and deadline limits. Paths are sent
as quoted, untrusted data. Failed reads and reads withheld by context fitting remain missing for
coverage and are excluded from the prompt. Approval resumes retain the prompt count and receipts
in the existing task transcript and continuation. The prompt is stored with role `continuation`.
Task evidence and task-session history show it as a separate role with quoted source text.
Providers receive it as a user message.

As with turn checkpoints, upgrade every node before running shadow reviews with this feature.
Pause dispatch and drain outstanding shadow review inbox work before starting a mixed-version
rollout. Raft can replay the role as an existing string field, but an older OpenAI-compatible
runner can send that string directly to the provider, which may reject it. Pausing dispatch after
a continuation has been saved does not make resuming that task on an older binary safe. See
[Rolling upgrades](ROLLING_UPGRADES.md).

**Slice receipt.** `SliceReceipt(plan, task, recheck, dispatch, now)` needs a terminal task owned by the plan's
owner (`ErrTaskNotTerminal`, `ErrTaskMismatch` otherwise). COMPLETE needs state completed, a recorded final
answer, no unknown outcome, every required and rules path covered, and a recheck of head and base equal to the
plan's. A moved or missing recheck, an uncovered path, a missing final answer or a denied, cancelled or expired
task is PARTIAL with the missing list
(`head:`, `base:` and `rules:` entries, plus `recheck:` and `task:` markers). An `outcome_unknown` task or any
unknown tool outcome is UNCERTAIN. Equal head and base pins are allowed: reads are indexed by (commit SHA, path)
and then mapped onto the plan's requested head, base and rules entries, so one read at that SHA credits all of them.

**Dispatch contract.** `Dispatch` carries the durable inbox association: inbox ID, task ID, plan ID and attempt.
PR6 must build it from the inbox item's trusted metadata, never from model output, and this package does not read
the inbox. `SliceReceipt` refuses with `ErrDispatchMismatch` unless the task's ID equals `Dispatch.TaskID`, the plan's
slice ID equals `Dispatch.PlanID`, the plan's attempt equals `Dispatch.Attempt` and the inbox ID is set; the receipt's
inbox ID is copied only from `Dispatch`.

**Head-complete marker.** `WriteSliceReceipt(ctx, store, plan, planned, task, recheck, dispatch, now)` takes the full
planned slice ID set (sorted, unique, bounded by `MaxPlanSlices`, plan-shaped IDs only, including the plan's own;
`ErrPlannedSlices` otherwise). After storing the slice receipt it reads that key's receipts, and when every planned
slice is COMPLETE and no marker exists it writes one marker receipt with the reserved slice ID `HeadCompleteSlice`,
status COMPLETE, recheck head and base equal to the key, and the sorted planned slice IDs as its covered list. It is
create-if-absent like every receipt, so it is never written twice. The reserved ID is valid for the store's slice ID
pattern, and a full plan (256 IDs of 33 bytes) is far inside `MaxReviewPaths` and `MaxReviewPathBytes`, so the list
needs no hash. A marker is well formed only if it is COMPLETE, has no missing paths, rechecks its own head and base, and
lists a non-empty sorted unique set. A marker never counts for another key, because receipts are bound by every identity field.

**Head reviewed.** `HeadReviewed(key, planned, receipts)` is true only when every planned slice ID has a COMPLETE
receipt bound to exactly the key (owner, bot, repository, PR, head, base, skill and version), with no missing
paths and a recheck equal to its own head and base. `Evaluate` takes the head's planned slice IDs; with none the
head is never reviewed. The current head uses only this rule and never the marker, so a marker written for a different
plan (another attempt) cannot clear the hold. For earlier heads, only well-formed head-complete markers count: they date the previous review (the baseline for
re-requests and follow-up) and release `new_head`; a lone completed slice never does, and nothing for an earlier head can
clear a hold. A caller fills `BaseState.ReviewedHead` for a stacked base with `BaseReviewed`,
which uses `HeadReviewed` on the base pull request's own key and plan and also requires the base head to equal the child's pinned base SHA.

**Earlier heads and reviewed bases in the dispatcher.** After harvest, the dispatcher reads the pull request's
head index once (`PRHeads`, at most `MaxReviewHeadsPerPR` entries, one prefix read) and fills `Snapshot.Earlier`.
`Evaluate` counts an entry only when it matches the key in every identity field except head and base, so another
owner, bot, repository, pull request, profile skill or profile version never counts, and an entry for the current
head is not an earlier head. Entries date the baseline for `new_head`, follow-up and re-request exactly like an
earlier head's marker. Both earlier-head history and reviewed-base release start at contract 14: below it
(`ReviewHistoryActive` false) the dispatcher loads neither and the decision is unchanged. A failed read adds the
`review_history` unknown source, which holds; it never releases. The index keeps the newest
`MaxReviewHeadsPerPR` entries across all profile versions, so a full window may have pruned the profile's last
earlier head. Only a usable earlier head counts: same pull request and profile, another head SHA and a valid time, the
same rule `Evaluate` applies. An entry for the current head on an older base is not one. A full window without a usable
earlier head adds `review_history` and holds; one with it is newer than anything pruned, so the latest baseline is
always present.

`Collect` keeps the matched base pull request's number, head SHA and base SHA in `BaseState`. When the policy is
`base_merged_or_reviewed` and the base is found and not merged, the dispatcher derives the base key (same owner,
bot, repository, skill and version, the base pull request's number and its current head and base), reads that
key's receipts and sets `ReviewedHead` only when a well-formed head-complete marker exists and `BaseReviewed`
holds for the slices it lists. A base whose head moved after its review is no longer the child's pinned base, so it
is not matched and the hold stays; a failed read leaves `ReviewedHead` false.

## Explicit shadow dispatcher

Completed native plans also produce a Markdown attachment in the owning Hob's Hearth and Files. After harvesting, the dispatcher requires the same complete slice set as `WriteSliceReceipt`, loads the linked stored task results, then rechecks both PR pins. Partial plans and moved or unavailable pins produce no report. A completed coverage receipt alone does not imply an approve suggestion: malformed results, missing evidence or report truncation label the report incomplete.

The final task reply should end with one `review-result` fenced JSON block containing `v: 1`, `summary`, `findings: [{path, line, text}]`, `missing_evidence: []` and `outcome` (`approve`, `comment` or `request changes`). The block is limited to 8192 bytes, summaries to 1024 bytes, findings to 16 with 2048 bytes of text each, and missing evidence to 16 strings of 1024 bytes each. Unknown or duplicate members, unplanned paths and lines beyond the recorded head-side file reads invalidate the block. Invalid or absent blocks become quoted plain replies with outcome `not stated`. Trusted code renders all text as quoted evidence and constructs file links at the pinned head. The attachment is bounded below Hearth's 64 KiB limit; truncation is explicit and incomplete.

`memory.ReviewReportTurnID` hashes the responsibility ID, full review key and sorted planned slice IDs. `PostDelivery` derives its delivery and artifact ID from the Hob and that turn ID. The attachment, delivery and identity commit together through the existing Hearth Raft revision guard; retained artifacts also prevent a retry recreating an archived, pruned delivery. Competing services refresh after a failed revision check and retry the same identity. No separate sent flag or protobuf record is needed. Reports retain the owner, current Hob team and accumulated local-only restriction. Existing deliveries are checked before loading tasks again. A task pruned before the first projection produces an incomplete report with missing evidence and outcome `not stated`; it is conservatively local-only because its restrictions can no longer be proved. Other retrieval and delivery failures are returned for the next scheduled firing to retry. Hearth must be enabled on a node running review discovery. Nothing is posted to GitHub.

`github:review-shadow` is a native scheduled-task handler. It runs only when contract
13 is already active, the GitHub App connector and team inbox are available, and a
live responsibility names the same owner, bot and repository in SHADOW mode. It
never creates a responsibility, activates a contract, installs a schedule or writes
to GitHub. Existing Warden schedules must remain running throughout acceptance.

An operator-configured `ScheduledTaskRecord` uses owner `bot:<bot-id>`, handler
`github:review-shadow`, and these parameters:

| Parameter | Meaning |
| --- | --- |
| `requested_by` | canonical owner, `user:<id>` |
| `responsibility` | live responsibility ID owned by that human and bot |
| `repository` | one repository admitted by the responsibility |
| `pr` | one explicit positive PR number |
| `rules` | JSON array of repository rules paths declared by the operator for this profile |

The explicit one-PR form is kept for operators who want to pin a single PR and for
acceptance runs. It is not created by the console. Discovery (below) calls the same
`Dispatcher.Run` for each pull request it finds, so both forms share one admission path,
one inbox identity and one set of receipts. The operator must select the correct rules and
perspectives for the pinned profile. Read-only queries do not stamp an observation; running
this handler is an explicit state-writing operation. The first run persists the first-seen
observation and honours the full quiet period, rather than treating old GitHub update times
as an observation. Source failures, truncation, a moved head, incomplete rules and denied
repository reads cannot become an eligible dispatch.

For an eligible head, plans come from the complete changed-file list, with rules at
the base and source files at their respective pinned commits. File groups split
deterministically against the rendered inbox body limit, including the rules and
prompt. Planning reserves the maximum encoded revision width so a responsibility
revision alone keeps the existing slice identities. Required material that cannot
fit in a single slice fails before eligibility is recorded.

At most two new inbox tasks are admitted per firing. Each plan uses a deterministic
inbox ULID derived from its slice identity and the immutable first-seen timestamp.
`PostOnce` returns the existing item after a replay or leader change and preserves
any linked task. The same Raft transaction commits the inbox item and a durable
admission marker. A failed admission leaves neither record, so a retry can proceed.
Pruning a terminal item retains its marker and prevents readmission. Physical
snapshots carry the admission markers. Contract 13 activation verifies support on
every member before admitting any review work. The plan is persisted in the inbox
correlation field, and its identity,
owner, bot and sender are checked before its task can produce a receipt. The task
runs with a fixed ceiling containing only skill inspection, the clock and GitHub
reads. Existing bot, tool and repository policy still apply; the ceiling grants
nothing by itself. No shell, messaging, delegation or GitHub writes are allowed.

Subsequent firings harvest terminal linked tasks through the existing coverage-bound
receipt writer, with a fresh head/base recheck. A slice that already has a receipt is
skipped during receipt harvesting without reading its task or the pull request, unless every slice is COMPLETE and the
head-complete marker is still missing, which the write then repairs. Report projection reads completed task results until its delivery is recorded. The tasks of the
remaining slices are read first, and one fresh head and base read taken after the last of
them serves every receipt written in that run, so a recheck always postdates the task it
vouches for and a run costs one extra read however many slices finished. A newer mismatch, closed PR or unavailable recheck holds further dispatch. A report claiming full review cannot
substitute for recorded reads. Missing rules or paths stay PARTIAL, unknown execution
stays UNCERTAIN, and every planned slice must be COMPLETE before the head is reviewed.
Non-terminal tasks are left alone. With contract 15 active, an uncertain task without a recoverable checkpoint
is automatically restarted at most twice only when its linked task inbox item has the trusted operator
sender, reserved shadow-review correlation, replicated review-admission marker, matching owner/bot
bindings and valid caller authority, and both stored tool ceilings are bounded by the shadow read-only
allow list; the atomic task/inbox restart records the interrupted evidence and creates no owner approval request.
At the cap, or if any check fails, the existing owner approval behaviour remains; partial slices and
author re-requests do not create a new attempt. Planning limits files and inbox body
size, but cannot ensure all required outputs fit the provider window together. A slice that cannot
fit stays incomplete. Future automatic retry planning must bound attempts and avoid repeating the
same infeasible slice. Replanning incomplete slices,
active mode, owner configuration UI and production cutover remain follow-up work. An
already completed inbox item is not reused as a fresh review.

## Repository discovery

`github:review-discovery` finds the pull requests for one responsibility. It is a native
scheduled-task handler on the same dormancy rules as `github:review-shadow`: it does nothing
until contract 13 is active, and it refuses an active-mode responsibility before it lists
anything. It reads only the repositories the responsibility names, through the owner's GitHub
App connection run as the bot under the bot's repository policy, with no PAT fallback; the
credential path is `openReviewRun`, shared with the one-PR handler. It never writes to GitHub.

Each firing:

1. Lists open pull requests of every repository, one bounded page of `MaxPullRequests`. A
   failed or truncated listing makes that repository's pass incomplete: none of its pull
   requests is considered, nothing becomes eligible from it, and the repository is named in the
   schedule's `last_dispatch_status` and in `last_error`. Other repositories carry on. A
   repository with more than `MaxPullRequests` open pull requests therefore cannot be
   discovered; use the explicit one-PR form for it.
2. Applies the responsibility's author include and exclude lists to the listed author (the same
   `Policy.AuthorAllowed` the dispatcher applies), so filtered pull requests cost no reads.
3. Orders the candidates by repository, then PR number, and takes at most
   `MaxDiscoveredPRsPerRun` (8) after the `review_cursor` schedule parameter, which holds the
   last key finished. It does not wrap inside a firing, so each rotation reaches every pull
   request once; an absent, malformed or stale cursor restarts the rotation.
4. Visits every pull request in the window, in order, whatever is left of the budget, so each
   is observed, has its readiness recorded and has finished work harvested. A firing admits at
   most `MaxDispatchPerRun` (2) slices in total, as the one-PR form does, spread round-robin:
   a pull request takes at most one slice per pass (`discoverySliceShare`), and only slices
   left over after the first pass go round again to the pull requests still owed some. One
   large pull request therefore cannot hold the budget, or the window, against the others.
5. A pull request that was owed slices but met an empty budget keeps its turn: the cursor stops
   just before the first such pull request, so the next window opens with it. Each firing's
   cursor still moves past at least the first pull request of its window, so a rotation always
   ends. A pull request that fails (an uncoverable path, a full inbox) is reported and the
   cursor moves past it, so one bad pull request cannot stall the rotation. A cancelled context
   stops the window without advancing past unvisited work. The firing has a
   `DiscoveryRunTimeout` of four minutes, inside the scheduler's claim lease.

Duplicate dispatch is prevented by the existing identities, not by discovery: observations are
create-if-absent, plans carry deterministic slice IDs, and the inbox ID is derived from the
slice ID and the immutable first-seen time. A retry, a lost completion or a leader change
repeats the same window and finds the same items. The cursor is advisory progress, and losing
it (a conflicting schedule edit during a firing) only repeats work that is idempotent.

## Schedule lifecycle

A responsibility owns exactly one scheduled task. It is created by the console and nowhere
else, so there is no seeding and nothing for an operator to configure by hand.

| Field | Value |
| --- | --- |
| `id` | `review-discovery-<responsibility id>`, derived, so no lookup is needed |
| `owner` | `bot:<bot id>`, as for every bot schedule |
| `handler_ref` | `github:review-discovery` |
| `params` | `requested_by` (the owner), `responsibility`, `rules` (JSON), plus the handler's `review_cursor`, `last_dispatch_status` and `last_error` |
| `schedule` | the `schedule` member (default `DefaultReviewDiscoverySchedule`, `@every 15m`), checked by `scheduler.ParseAgentSchedule` |
| `enabled` | true only while the responsibility is shadow |

`rules_paths` are the repository rules paths the profile reviews against. They live on the
schedule and are validated by `readiness.CheckRulesPaths` (the planner's own path
rules, so a path that cannot be proven read is refused at the door).

The two writes are separate Raft entries, so the order is chosen so that every failure is
visible and repairable and none leaves a schedule firing without a responsibility:

- Create validates the cadence and rules first, saves the responsibility, then creates the
  schedule. If only the second step fails, the error names the responsibility, the record
  reports `schedule.state` `missing`, and a PATCH repairs it (a missing schedule needs
  `schedule` and `rules_paths` again, since nothing else holds the rules).
- Update and mode change save the responsibility, then reconcile the schedule. Reconcile
  computes the whole desired schedule from the saved record, so repeating any PATCH repairs
  drift. Switching to active pauses the schedule, since the handler would only refuse;
  rolling back resumes it from now.
- Delete checks the revision, removes the schedule, then retires the responsibility. A failure
  between the two leaves a visible idle responsibility that a retried delete removes, and
  never an orphan schedule.
- Every schedule write is a revision-checked claim: create uses expected revision zero (only
  when absent), edits use the revision read and the current claimer, and a conflict is retried
  against fresh state. A firing's own claim is therefore never clobbered. The schedule is read
  back by its derived ID and refused (`403`) unless its owner, handler, requester and
  responsibility all match, so one owner cannot reach another owner's task.
- The schedule is not an agent routine. `schedule_list`, `schedule_get`, `schedule_update` and
  `schedule_delete` act only on `agent:turn` records, so no bot turn can see, change or delete
  it, and a refusal reads as "not found". The console is the only writer.
- The scheduler claims a task only when its handler is registered on the leading node (see
  [SCHEDULER.md](SCHEDULER.md)), so a schedule written before every member runs this handler
  waits, unclaimed and free of Raft traffic, for a leader that has it.
- As a backstop, the handler removes its own schedule when its responsibility no longer exists.
  Retired IDs are never reused, so a missing responsibility can only mean an orphan. It does
  this only for a missing responsibility, never for an inactive contract or an outage.

A paused schedule (active mode) does not fire, so an orphan that is also paused would not
remove itself; the console's delete order is what keeps that case from arising.

Activation acceptance must exercise the handlers on the deployed image, inspect the
actual task receipts and decisions, and verify replay behaviour before transferring
any responsibility away from Warden. A passing unit test or a manually written
review report is not that acceptance result.

Runbook for one responsibility, after contract 13 is active on every member:

1. Create it over REST with `repositories`, `profile_skill` and `rules_paths`. Confirm the
   record's `schedule.state` is `scheduled`; `missing` means repeat a PATCH with `schedule`
   and `rules_paths`.
2. Wait for a firing and read `schedule.last_outcome` (pull requests visited, slices queued,
   and any repository whose listing was incomplete) and `schedule.last_error`.
3. Inspect the queued review tasks, then their receipts and decisions once they finish. Replay
   by waiting for another firing: it must queue nothing new for an unchanged head.
4. To stop, DELETE the responsibility at its revision, which removes the schedule first.
   Switching to active also pauses discovery, but active dispatch does not exist yet, so that
   is a cutover record and not a way to run.

## Shadow compare

`lobslaw review compare --bot <id> --responsibility <id> --legacy cases.json [--json]` reads the
decisions route and diffs it with a legacy cases file. It writes nothing. The data contract is
unchanged: it reads the retained log only, so it sees at most the newest
`MaxReviewDecisionsPerResponsibility` evaluations.

Connection follows `lobslaw login`, not the gRPC live commands: the review state has no gRPC
surface, and the mTLS operator identity is not an owner, so the owner check could not be made.
The command sends the enrolled user's Bearer JWT (`--token` or `LOBSLAW_LOGIN_TOKEN`) to the
gateway named by `--url` (or `LOBSLAW_GATEWAY_URL`), or to the loopback gateway port from
`--config`. A non-loopback URL must be https, a URL with credentials is refused, and a redirect
is never followed, so the token cannot leave the host the operator named.

**Decision classes** (`readiness.Class`, `internal/github/readiness/classes.go`) group the hold
reasons; `ClassOfHold` maps any string outside the vocabulary to `evidence`, and an ineligible
decision with no hold is `evidence` too.

| Class | Hold reasons |
|---|---|
| `eligible` | none |
| `not_open` | `not_open` |
| `draft` | `draft`, `draft_unknown` |
| `own_author` | `own_author` |
| `stacked` | `stacked_base` |
| `quiet` | `not_observed`, `quiet_period` |
| `reviewed` | `reviewed_head` |
| `follow_up` | `awaiting_author`, `ambiguous_reply`, `negative_reply` |
| `checks` | `checks_pending`, `checks_failing`, `cancelled_unsuperseded` |
| `evidence` | `unknown_evidence`, `truncated`, `stale_snapshot` |

A test fails if a new `HoldReason` is not mapped.

**Native class set per head** (repository, PR, full head SHA): every class of the newest
decision for that head, plus `eligible` when any retained decision for it was eligible. A head
that became eligible and was then reviewed therefore agrees with both `eligible` and `reviewed`.
A legacy case agrees when its class is in the set; otherwise it disagrees. A legacy case with no
native decision is `legacy_only`, and a native head the file does not list is `native_only`.
Rows are ordered by repository, PR and head, so output is identical for any input order.

**Legacy file.** A single JSON object `{"cases":[{"repo","pr","head","expect","note"?}]}` decoded
with `encoding/json/v2`, unknown and duplicate members rejected. It is untrusted: at most
`maxLegacyFileBytes` (1 MiB, read through a limit, regular files only) and `maxLegacyCases`
(5,000); `repo` is `owner/name` (lowercased), `pr` is 1 to 2^31-1, `head` is 40 hex characters,
`expect` is a class, and a repeated (repo, PR, head) is refused. `note` is bounded and then
ignored and never printed, which is how free text is ignored without loosening the strict decode.

**Exit status.** 0 when every legacy case agrees (native-only is informational); 3 when any case
disagrees or is legacy-only, so a script gating cutover cannot pass on unverified cases; 2 for a
usage error; 1 for any other failure. Tests: `TestReviewCompare*` in `cmd/lobslaw`, and
`TestReviewDecisions*` in `internal/console` and `internal/gateway`.

## Cutover today

Mode is a recorded switch. Active pauses the discovery schedule and `Dispatcher` refuses an
active responsibility, so nothing is dispatched or posted in active mode: cutover currently
means the native reviewer stops and the legacy reviewer stays responsible. Rollback resumes
discovery from now. The record keeps the latest mode change (`mode_changed_by`, `_at`, `_reason`);
from contract 14 every change is also kept in the mode history (above) and read with
`lobslaw review history`. The user runbook is in
[GitHub](../user/features/github.md).

Shadow tasks have a read-only tool allowlist, including when
`own_author_repositories` admits a pull request by the reviewer's own login.
