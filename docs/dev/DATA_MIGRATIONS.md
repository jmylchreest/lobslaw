# Design: persisted data compatibility

## Overview

Data format support is independent of release numbers. Startup, physical recovery
and portable import share the ordered migration runner in `internal/dataformat`;
their adapters own validation, locking and publication. No application feature,
agent tool or console endpoint owns migrations.

The initial versioned release requires a coordinated stop and upgrade of all Raft
members. Moving from migration-only binaries to rolling control still requires
that initial coordinated transition. Later rollouts use the explicit contracts
in [ROLLING_UPGRADES.md](ROLLING_UPGRADES.md), without arbitrary historical
compatibility. Never downgrade an upgraded directory: restore the retained
pre-upgrade source using its original binary and keys instead.

## Interfaces and boundaries

- `dataformat.Upgrade[T]`: ordered, deterministic transformations of isolated data;
  rejects unsupported versions, missing paths, ambiguity and cancellation.
- `dataformat.NormalizeLog`: translates only the historical protobuf envelope.
  `compatibleLogStore` supplies the same canonical bytes for Raft replay and peer
  replication. Original committed log bytes, terms, indexes and membership survive.
- `memory.InspectData`: offline validation under the state and Raft database locks.
- `memory.OpenNodeStore`: node-startup preflight before state migration or derived
  index rebuild. It validates retained logs/snapshots under the existing DB locks
  and durably retains a private core-data image before migrating populated legacy
  state. Missing state with retained artifacts is checked before creation.
  A node already on a versioned contract (2, 3 with the embedding outbox, 4, 5, or 6)
  restarts with no migration and no backup; state whose buckets exceed its
  contract, such as an outbox below 3, is refused before anything is written.
- `memory.MigrateData`: validates the source, builds and validates a private copy,
  then publishes a new directory. Never overwrites the source or an existing target.
- State open and snapshot restore: format metadata and supported buckets are
  checked; version changes use staged snapshot publication and a retained backup.
- `archive.Upgrade`: normalizes authenticated portable records in memory before
  the existing import planner applies ownership mappings and paused restore rules.
- gRPC compatibility guards: versioned mutation endpoints and server enforcement, in
  addition to mTLS. The leader also checks a proposed member before adding it.

## Supported formats

| Surface | Current | Historical handling |
|---|---|---|
| State database / physical snapshot | 19 (session execution floor) | Unversioned known buckets: validate, preserve encrypted records, add manifest |
| Raft command envelope | 1 | Explicit historical profile for colliding fields; additive version on new proposals |
| Physical directory manifest | 1 | Missing manifest allowed only when historical interpretation is unambiguous or explicitly selected |
| Portable knowledge archive | 2 | Schema 1 upgrades without inventing SourceID; owner/source mappings remain explicit |

The state manifest names the required persistence protocol. Future versions or
unknown buckets are refused before recovery publishes an image. Normal startup of
an already-current store retains existing per-record corruption handling; migration
and recovery validate ciphertext before publication.

Rolling-capable binaries retain the replicated active contract during binary
rollout. The readable state/protocol pairs are 1 / `lobslaw-data-v1-main`,
2 / `lobslaw-data-v2-teams`, 3 / `lobslaw-data-v3-embed-outbox`,
4 / `lobslaw-data-v4-watch`, 5 / `lobslaw-data-v5-bot-capacity`, 6 / `lobslaw-data-v6-work-audience`, 7 / `lobslaw-data-v7-connector-provenance`,
8 / `lobslaw-data-v8-untrusted-exposure`, 9 / `lobslaw-data-v9-exposed-actions`,
10 / `lobslaw-data-v10-work-restrictions`, 11 / `lobslaw-data-v11-review-state`,
12 / `lobslaw-data-v12-review-retirement`, 13 / `lobslaw-data-v13-review-admissions`,
14 / `lobslaw-data-v14-review-history`, 15 / `lobslaw-data-v15-task-restart`,
16 / `lobslaw-data-v16-session-cas`, 17 / `lobslaw-data-v17-local-only`,
18 / `lobslaw-data-v18-hearth-local-only`, and 19 / `lobslaw-data-v19-session-floor`.
The ordered migration registry is 0 → 1 → 2 → 3 → 4 → 5 → 6 → 7 → 8 → 9 → 10 → 11 → 12 → 13 → 14 → 15 → 16,
but opening or migrating a contract-2 directory does not activate 3. Only an
already-contract-3 historical directory takes that migration step. Online
activation creates the outbox and commits its one-shot backfill with the contract
and watermark; see [ROLLING_UPGRADES.md](ROLLING_UPGRADES.md). The 3 → 4 step adds
no bucket and only records the format; nothing infers contract 4 from an
unversioned directory, so opening or migrating a contract-3 directory leaves it on
3 until the cluster activates 4. The 4 → 5 step also adds no bucket;
contract 5 enables the bot group capacity check on new Raft writes. The 5 → 6
step adds no bucket and admits optional audience fields without rewriting legacy
records or inferring private authority. Existing directories retain their active
contract until explicit activation.

The 6 → 7 step admits `ConnectorProvenance` metadata on messages, sessions,
continuations, task and inbox records, routines, commitments and memories. The
RPC response/request and bounded inbox projection carry the same enum. There is
no new bucket or backfill: absent metadata cannot prove a legacy record clean.
Contract 7 is manual. Before proposal or forwarding, ordinary writes clear only
unsupported audience/provenance fields; strict raw-entry and archive validation
still refuses unsupported fields. Missing provenance retains the legacy learning
rules throughout rollout. Compaction runs and preserves the combined marker.


The 7 → 8 step admits the boolean `untrusted_exposure` beside every
`connector_provenance` field. Contract 8 is manual, adds no bucket and performs
no backfill. Ordinary writes recursively clear unsupported exposure before
proposal or forwarding, preserving provenance at contract 7. Strict raw-entry
and archive validation still reject exposure below 8. Summaries and resumed work
retain the flag after activation; binaries installed before activation cannot
persist this new protection across discarded historical content.

The 8 → 9 step admits `BotRecord.exposed_actions` (field 19). Contract 9 is
manual, adds no bucket and performs no backfill. Ordinary writes recursively
clear the setting before proposal or forwarding below 9; strict raw-entry and
archive validation reject it. Empty and unknown values require approval. Install
compatible binaries on every member, activate 9 explicitly, then reapply any
settings attempted during rollout. The first exposing tool name is runner-local
and adds no persisted field.

Historical Raft profiles are fixture-backed:

- `main-v0`: released main at `5f4e6c4`; fields 37/38/39 are sharing/calendar.
- `pr348-v0`: #348 at `9c651d6`; bot is 51, inbox/group are 38/39.
- `pr348-early-v0`: #348 at `ad38c95`; bot/inbox/group are 37/38/39.

The initial migration-only #348 binary supported both team profiles and upgraded
format 1 main state to format 2 team-capable state. The foundation binary without
#348 refuses team payloads/buckets. That initial protocol change required a
coordinated upgrade; rolling-capable binaries now activate reviewed contracts
separately from binary installation. A less capable binary never silently drops records.

A profile must describe the retained **unversioned log history**, not merely the
last installed binary. Mixed histories that reused a number for two meanings
cannot be resolved by one profile and are not supported automatically. Do not
choose a profile by trial and error. An ID-only delete can decode under either
schema. Resolve provenance first; ambiguous histories need an explicit per-index
migration designed from that history. New versioned entries remove this ambiguity
for future changes. Fixtures and their exact schema hashes live in
`internal/dataformat/testdata`.

## Operator workflow

Stop all source cluster nodes before copying or upgrading physical data. Retain
configuration, certificates and the original memory encryption key separately.
The command copies only state.db, raft.db and snapshots; it does not clone machine
identity files, attachments or provider secrets. A physical copy retains Raft
membership and must not be booted as a second copy of the original node.

```sh
lobslaw data inspect --data-dir /srv/lobslaw --memory-key-ref env:LOBSLAW_MEMORY_KEY --legacy-format main-v0
lobslaw data migrate --data-dir /srv/lobslaw --output /srv/lobslaw-upgraded --memory-key-ref env:LOBSLAW_MEMORY_KEY --legacy-format main-v0
```

`inspect` is the preflight/dry run. The source is opened read-only and locked;
missing files, wrong keys, incompatible versions, unsafe paths, corrupt pages or
ambiguous logs fail. `migrate` creates a private sibling staging directory. Copy or
validation errors leave the source intact and do not publish the requested output.
Publication is a rename followed by directory sync. A post-publication sync error
names the destination and requires inspection; it is not reported as success.
Interrupted staging directories are never automatically selected as live state.
The retained source is the complete rollback image. Keep sufficient disk space for
the source, destination and snapshot/state staging copies; failed writes abort.

Configure the destination data directory with `[memory] restore_mode = true` and
upgrade all members before restarting. Review pending tasks and any external
operations that may already have happened after the backup was taken. Stop the
node again, then acknowledge that review explicitly:

```sh
lobslaw data accept-recovery --data-dir /srv/lobslaw-upgraded --memory-key-ref env:LOBSLAW_MEMORY_KEY --acknowledge-external-effects
```

Only then disable restore mode. Neither migration nor acknowledgement executes
pending work itself, resets revisions, changes owners, or grants new authority.

For encrypted backup repository generations, keep using `lobslaw backup restore`.
These are portable knowledge archives, not physical Raft images. They remain
immutable: authenticate the complete archive, upgrade an in-memory copy, then use
the existing preview/apply workflow and owner mappings. Credentials and membership
are not portable archive content. Missing keys cannot be repaired by migration.

## Acceptance criteria

- Historical wire fixtures normalize without modifying source bytes or revisions.
- ID-only ambiguous payloads and unknown future versions are rejected.
- Unsupported feature stores are not opened by a less capable binary.
- Physical migration preserves original state/log bytes and refuses existing output.
- Cancellation, bad keys, symlinks and corrupt snapshots cannot replace live state.
- Snapshot publication retains the existing interrupted-restore recovery behavior.
- Old peers cannot dispatch versioned Raft mutations; new peers interoperate.
- Portable schema 1 imports retain explicit identity/ownership requirements.
- Recovery requires deliberate acknowledgement before normal execution.

## Real-install upgrade rehearsal

`scripts/startup-upgrade-rehearsal.py` runs complete historical `lobslaw run`
processes, drives their real mTLS APIs and authenticated REST conversations, stops
them, and installs the candidate against their persisted data. It also builds its
workload client against the historical protobuf module: historical log bytes are
produced by the old implementation, rather than simulated by the new one.

The scenarios cover:

- Main `5f4e6c4`: unversioned ordinary data migrates during normal startup; its
  startup backup is checked byte-for-byte and booted with the original binary.
- The same old install after sharing memory and writing historical connector
  state: colliding log field 38 refuses startup without changing core files;
  verified `main-v0` offline migration, recovery acknowledgement, and rollback to
  the original source are exercised.
- `4b1179a`: an existing contract-1 install updates in place; future-format data is
  refused without changing its files.

Each install has 64 explicit vector memories, 32 episodic memories and their
generated vectors, pinned profile entries, a synthetic encrypted credential, a
disabled scheduled task, a future commitment, user preferences, and a four-turn
conversation. `--snapshots` adds 9,000 real writes and waits for the old binary's
own Raft snapshot. Checks include encrypted record fingerprints, ownership,
Unicode, embeddings/search, transcript replay into the provider, contract 1 → 2
automatic activation, bot creation/readback, new writes, browser-cookie persistence,
and repeated restarts. Built-in housekeeping tasks may legitimately advance after
the preservation checkpoint. Only the external LLM/embedding provider is stubbed.

Example on Linux with Go and Docker (run from the repository root):

```sh
ROOT="$PWD"
WORK="$(mktemp -d)"
export CGO_ENABLED=0
git worktree add --detach "$WORK/legacy" 5f4e6c4
git worktree add --detach "$WORK/versioned" 4b1179a
go -C "$WORK/legacy" build -o "$WORK/legacy-node" ./cmd/lobslaw
go -C "$WORK/versioned" build -o "$WORK/versioned-node" ./cmd/lobslaw
go build -o "$WORK/candidate-node" ./cmd/lobslaw
go -C "$WORK/legacy" build -o "$WORK/legacy-probe" "$ROOT/scripts/upgrade-probe/main.go"
go -C "$WORK/versioned" build -o "$WORK/versioned-probe" "$ROOT/scripts/upgrade-probe/main.go"
go build -o "$WORK/probe" ./scripts/upgrade-probe
docker pull debian:12-slim
python3 scripts/startup-upgrade-rehearsal.py \
  --legacy "$WORK/legacy-node" --versioned "$WORK/versioned-node" \
  --candidate "$WORK/candidate-node" --legacy-probe "$WORK/legacy-probe" \
  --versioned-probe "$WORK/versioned-probe" --probe "$WORK/probe" \
  --output "$WORK/evidence" --snapshots --container-image debian:12-slim
```

Containers run as the invoking user's UID/GID and are recreated with the same
bind-mounted installation and hostname. Omitting `--container-image` runs native
binaries. Use `--scenario direct|ambiguous|versioned` to repeat one scenario. Allow
several minutes for real snapshot timers and the normal activation stability
windows. The private output retains `report.json`, node logs, provider requests,
before/after fingerprints, original data, and backups; running nodes are stopped
on completion or failure.

## Extending support

Add a format-specific transformation and fixture for every new version, then bump
its writer version. Do not renumber released protobuf fields. New persisted
semantics require a compatible reader on every configured member, including
non-voters. Rolling control negotiates the explicit supported set and gates new
writers until the reviewed contract activates. Matching Go/protobuf compilation
does not prove semantic compatibility: every new contract needs its schema/command
migration and an actual binary pair, as required by ROLLING_UPGRADES.md.


## Compatibility dispatch and performance

Persistence mutations use the typed service descriptors under a versioned gRPC
service name (`lobslaw.persistence.v1.*`). Pre-control servers do not register
these names, so reconnecting to an older process cannot dispatch a mutation after
a successful handshake with a different process. Server interceptors still check
protocol metadata and mTLS peer authority on every call, including streams.
Discovery and membership checks retain explicit `GetPeers` negotiation; ordinary
Raft RPCs no longer pay a separate serial negotiation round-trip.

Retained-log validation decodes entries on replication reads and startup scans
every retained entry. Snapshot inspection first copies the repository into a
private temporary directory because the HashiCorp constructor writes a permission
test file. Source repositories are never passed to that constructor. Budget space
for this repository copy plus the individual validation image. Symlinks and
special files are rejected before library access.

```mermaid
flowchart LR
  CLI[Operator CLI] --> A[Storage adapter]
  A --> F[Neutral format transformations]
  A --> C[Private candidate]
  C --> V[Validate and sync]
  V --> P[Publish new directory]
  S[Read-only source under locks] --> A
  N[Typed gRPC clients] --> E[Versioned persistence endpoint]
  E --> G[mTLS and protocol gate]
  G --> R[Raft admission and FSM]
```

```mermaid
sequenceDiagram
  participant O as Operator
  participant A as Migration adapter
  participant S as Locked source
  participant T as Private staging
  O->>A: inspect or migrate
  A->>S: Read state, logs and snapshot repository
  A->>T: Copy snapshots before library inspection
  A->>T: Validate versions, framing and ciphertext
  alt migrate
    A->>T: Build and validate full candidate
    A->>T: Sync and rename to new destination
    A-->>O: Recovery acknowledgement required
  else inspect
    A-->>O: Format report; source unchanged
  end
```

The 9 → 10 step admits `BotRecord.message_ceilings` and `work_restrictions` on
inbox items, task records, continuations, scheduled tasks and commitments. Contract
10 is manual, adds no bucket and performs no backfill. Ordinary writes recursively
clear these fields before proposal or forwarding below 10; strict raw-entry and
archive validation refuse them. Install compatible binaries on every member,
activate 10 explicitly, then reapply settings attempted during rollout. Previously
queued work without a ceiling retains its existing behaviour. The CI
`work-restrictions-upgrade` job uses the genuine contract-9 binary at `148f436f`.

The 10 → 11 step creates the `review_responsibilities`, `review_observations`,
`review_receipts`, `review_decisions` and `review_responsibilities_retired` buckets and admits the four review
payloads on `LogEntry`. Contract 11 is manual and performs no backfill. These
buckets are new, so nothing can be silently cleared: below 11 every write to them
is refused before proposal with `review state requires active data contract 11`,
the buckets are not created on open or restore, and strict raw-entry validation,
archive validation and a bucket scan of a below-11 database reject them. Install
compatible binaries on every member, activate 11 explicitly, then retry any review
write that was refused. Observations, receipts and decisions travel in Raft and
physical snapshots; the portable archive does not carry them. The CI
`review-state-upgrade` job uses the genuine contract-10 binary at `e9c370ce`.
See [REVIEW_READINESS.md](REVIEW_READINESS.md) for the record model.

The 11 → 12 step creates the `review_retired_counts` bucket and backfills it, in the
same transaction as the activation, with one count per owner taken from the
`review_responsibilities_retired` bucket. From 12 the FSM adds one to the owner's count on
every responsibility delete and refuses a create once the count reaches
`MaxReviewRetiredPerOwner`; below 12 it does neither, byte for byte as under 11. The change
adds no log payload or field, so nothing is refused or cleared before proposal, and a
contract-11-only binary cannot join the activation because it does not report support
for 12. Strict state validation rejects the counts bucket below 12 and any count that is not
a fixed-width value. Activation is manual: install compatible binaries on every member, then
prepare and finalise target 12. The CI `review-retirement-upgrade` job uses the genuine
contract-11 binary at `eeca43ad`.


## Contract 13 review inbox admissions

The 12 → 13 step creates `review_inbox_admissions`. A shadow inbox claim records
its admission in the same transaction as its inbox item. Ordinary pruning leaves
this marker intact. Before activation, proposals and replicas refuse shadow inbox
writes, and an existing store at contract 12 has no admission bucket. Deploy to
every member before preparing and finalising contract 13. Rollback to a binary
that supports only contract 12 requires a pre-activation physical backup once
contract 13 has been activated. The rolling test uses the contract-12 binary
from `ce1aafcb`.

## Contract 14 review history

The 13 → 14 step creates three encrypted buckets and admits one `LogEntry` payload and one
receipt field. `review_pr_heads` indexes each pull request's completed heads: when the FSM
applies a well-formed `head-complete` marker receipt it writes an entry under a hash of
`(owner, bot, repository, pull request)` and the completion time, in the same transaction, and
keeps the newest `MaxReviewHeadsPerPR` (32). `review_mode_history` records each mode change a
responsibility save makes (from, to, actor, time, reason, revision) under the responsibility ID
and a rising sequence, keeps the newest `MaxReviewModeHistory` (64) and is deleted when the
responsibility is retired. `review_posts` holds post intents for active mode: created if
absent for a live, active responsibility at the intent's revision, then moved once from
`pending` to `posted` with the GitHub review ID at the intent's revision. The post intent
payload (`LogEntry.review_post_intent`) and `ReviewReceipt.round` are refused before proposal
below 14 with `review history requires active data contract 14`; the head index and mode
history are written only by the FSM and have no payload of their own.

Activation backfills the index from every well-formed marker already in `review_receipts`
(bounded per pull request) and seeds one mode-history entry for each live responsibility that has
a recorded mode change, in the activation transaction. Below 14 the FSM reads the replicated
contract only when it applies a marker or a mode-changing save, writes nothing extra and
produces the state contract 13 produced, byte for byte. The buckets are not created on open or
restore below 14, strict validation refuses them there and checks every key's shape and that each
record sits under the key its content derives, and the portable archive never carries them.
Activation is manual: install compatible binaries on every member, then prepare and finalise
target 14. Rollback to a binary that supports only contract 13 needs a pre-activation physical
backup once 14 is active. The CI `review-history-upgrade` job uses the genuine contract-13 binary
at `87d4f58e` (`TestRollingReviewHistory`). See [ROLLING_UPGRADES.md](ROLLING_UPGRADES.md).

## Contract 15 task restart

The 14 → 15 step updates the state manifest. Existing records need no
backfill. Before activation, proposal validation and replica apply refuse
`LogEntry.task_restart`, task records with restart history, and review
receipts carrying a task restart count. Older slice receipts keep their
original keys. A restarted slice writes a separate receipt under the same
review key and slice ID with the restart count appended.

Restart and its execution claim each use a single Raft command and update
the existing task and inbox records together. The command requires both
record revisions to match. Install compatible binaries on all members before
preparing and finalising target 15. Rolling back to a binary that supports
only contract 14 requires a pre-activation physical backup. The CI
`task-restart-upgrade` job uses contract-14 baseline `b8b66c99`.
