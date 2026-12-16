# Review readiness state

Durable state behind owner-configured native pull request review (issue #684).
This page covers the replicated records only (data contract 11). The readiness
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
| `review_observations` | `ReviewObservation` | hash of the key fields | create if absent |
| `review_receipts` | `ReviewReceipt` | hash of the key fields, `/`, slice ID | create if absent |
| `review_decisions` | `ReviewDecision` | responsibility ID, `/`, evaluation time, short key hash | append to a live responsibility, newest `MaxReviewDecisionsPerResponsibility` kept |

Every value is encrypted at rest with the memory key by the store, like all state.

### Identity binding

Observations, receipts and decisions carry the same key fields: owner (the canonical
human), bot ID, lowercase `owner/repo`, pull request number, full 40-character
lowercase hex head and base SHAs, and profile skill name and version. The record
key is a length-prefixed SHA-256 over those fields, so no two identities share a key.
`ReviewStateStore` reads compare every key field and treat a difference as not
found, never as a cleared hold. A write whose entry ID is not the key derived from
its payload is refused by the FSM.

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

## Bounds

All limits are named constants in `internal/memory/review_state.go`: list sizes,
identifier and path lengths, reasons per decision, durations and retention.
Retention of observations, receipts and retired responsibility records is not bounded by this change.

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
