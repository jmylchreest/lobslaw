# Shared console operations

`internal/console` is the application boundary for browser and peer operations.
It has no HTTP, gRPC, compute or memory-store imports. Node wiring supplies the
existing bot, group, inbox, session, routine, memory, plan, prompt and learned-review
services through narrow interfaces. The gateway keeps compatibility aliases for
existing consumers; they do not create new stores or registries.

HTTP authenticates cookies/JWTs and applies CSRF protection before decoding an
operation. Shared operations accept verified claims and a context, derive the
owner, and enforce resource ownership and revision checks themselves. Calling an
operation directly therefore cannot bypass a guard in a router. Peer transport
must separately authenticate a node certificate and validate the forwarded user;
a node certificate alone never establishes a resource owner.

The shared layer preserves the public data projections rather than returning
storage records wholesale. Bot PATCH retains omitted/empty/false distinctions.
Task approvals and learned review retain their existing human-facing services,
separate from execution claims and model authoring. Prompt operations recheck the
recipient and expiry; the legacy unauthenticated local development path remains
an explicit HTTP-only behavior and is never available to forwarded peers.

Domain inbox filters, ownership rules and queue errors live in `internal/bots`.
The memory service retains compatibility aliases for existing callers. Revision
conflicts implement `errors.Is(err, types.ErrConflict)` while preserving existing
Raft error behavior. Prompt storage is supplied as an interface and shares neutral
prompt sentinels with the turn layer. Gateway production files must not import
memory or BoltDB; an architecture regression test enforces that boundary.

## Delivery stack based on PR #348

1. Shared operations and removal of gateway storage dependencies.
2. Replace the backend's synthetic HTTP dispatch with direct typed calls,
   including the streaming chat path. Preserve peer identity, cancellation and
   uncertain mutation outcomes; do not add automatic mutation retries.
3. Add an explicit build without the embedded web UI, with separate supported,
   enabled and available capability states. Explicit remote backends never fall
   back to local compute.
4. Generate browser contracts from the existing protobuf/Buf workflow while
   retaining intentional REST/config projections and exact revision values.

REST and gRPC now call the shared operations directly. Explicit protobuf
projections retain integer precision and optional field presence without a
protobuf/JSON round trip. Peer failures map domain errors to gRPC codes, including
cancellation and revision conflicts. The browser adapter performs only its own
HTTP decoding/encoding and calls a mutation once; an uncertain outcome is not
automatically retried.

Chat uses shared, transport-independent conversation routines in the gateway,
alongside the existing turn runner, conversation cache, gate and prompt services.
REST handles authentication, CSRF, uploads and SSE; peers supply verified user
claims and a typed event sink. Both reuse the same history/approval/resume
lifecycle. Stream send failure cancels the runner context, and progress goroutines
finish before the adapter returns. Task evidence retains its generated JSON
contract. No fake HTTP request, response writer, or backend handler dispatch
remains.

Tests cover direct operation ownership, unowned resources, stale revisions,
patch presence and large revisions, cancellation, prompt ownership and expiry,
stream failure, and existing local/remote console behavior.

## Building with or without the browser UI

A normal Go build supports the embedded UI. Run `make web` before compiling
to include its assets; set `ui-web` in the node functions to serve it. Missing
assets produce a diagnostic while APIs and other node functions keep running.

`make build-no-web` (or `go build -tags no_web ./...`) excludes the embed
directive, assets and node SPA mounting code, even if an earlier web build left
assets in the tree. It requires no Node/npm toolchain. `make test-no-web` runs
the Go suite for this variant. The binary still contains the same external
REST and cluster mTLS gRPC APIs and uses the same application services.

For containers, use `make docker-no-web` or
`docker build --build-arg WEB_VARIANT=no-web -t lobslaw:no-web .`.
The default `WEB_VARIANT=with-web` builds the existing UI. BuildKit skips the
Node/npm stage entirely for the no-web variant.

Capability discovery distinguishes `supported` (compiled into this binary),
`enabled`/`configured` (runtime intent), and `available` (mounted/usable).
Requesting `ui-web` in a no-web binary logs an explicit warning, preserves
that intent in discovery and keeps the HTTP API running without an SPA.

An explicit `[ui-web].backend` always takes precedence over local compute,
including in a no-web binary. Unavailability is reported; it never causes a
silent switch to local state or retries an uncertain mutation.

## Browser contracts and compatibility

`pkg/proto/lobslaw/v1/lobslaw.proto` is the shared schema. The Go generator
remains in `buf.gen.yaml`; `buf.gen.web.yaml` uses protobuf-es, with matching
generator/runtime versions pinned in `web/package-lock.json`. Run
`make proto-web` after editing the schema and commit `web/src/gen`. CI regenerates
and checks for drift. Ordinary Go/no-web builds do not install npm dependencies.

The browser imports generated JSON types through `web/src/api.ts`. Its small
type adapters describe the existing snake_case REST names, required public
fields, legacy integer representations and task/review protobuf JSON. Task
approvals use an explicit field selection; node configuration remains an
intentional handwritten allowlist. No cluster credentials or gRPC transport are
added to the browser, and adding a private record field does not automatically
change a server's public projection.

For legacy bot/group/inbox REST projections, revisions up to 2^53-1 remain JSON
numbers. Larger revisions are decimal strings, so JavaScript cannot round them.
Bot/group writes accept either representation and validate uint64 bounds without
floating-point conversion. The UI returns the revision unchanged. Existing
task/review protobuf JSON continues to use decimal strings for 64-bit fields.
Ordinary display counters may be converted for presentation; conditional-write
revisions must never be passed through `Number()`.

Schedules and monitors accept a request ID, so a repeated save returns the first
record. So do a report's **Ask for changes** and **Hand off**, which return the
first job. A hob's note is sent with the text it replaces, and is refused if the
saved note is no longer that. The workspace says so in `savesOnce`, `followsOnce`
and `checksNotes`. Its `revision` rises with each save, and a saved note is answered
with its own, so a page can tell a late answer from a newer note. A page left open while its node goes back to a version without them
is told to reload; it never saves without the check. A follow-up can still be sent
there without its ID, and a lost reply then says to look in **Jobs** first. One
whose reply was already lost keeps its ID, so an older node refuses it rather than
starting it twice.

Regression coverage includes omitted versus empty/false patches, generated enum
values, binary/JSON round trips at uint64 limits, and local/remote REST reads and
conditional writes with revisions above JavaScript's exact range.

## Consolidation and persisted schema

The four delivery stages are consolidated in PR #348 and reconciled with main.
Released Raft payload tags remain unchanged, including calendar integration state
(38) and settings (39), and credential owner/connector metadata. Unreleased bot
inbox and group payloads use tags 53 and 54. Buf breaking checks against main
verify the released schema remains compatible.

Pre-merge #348 development stores are supported through the migration foundation
below this PR. Use the fixture-backed `pr348-v0` or `pr348-early-v0` profile only
when it matches the retained unversioned log history; never guess mixed histories.
`docs/dev/DATA_MIGRATIONS.md` documents the offline inspect/copy workflow, retained
source, restore-mode acknowledgement and coordinated cluster upgrade. No fresh
store or deletion is required for a supported history. Team state uses format 2;
format 1 main stores upgrade through the same ordered migration registry.

## Routine history

`GET /v1/hearth/routine-history` combines the current owner's Hearth schedules
with their bots' routines using `types.RoutineHistory`. It carries the source,
owner, bot/team, time zone, next run, occurrence time and job/inbox/task references.
`console.Service.RoutineHistory` requires both current bot ownership and the saved
human requester; missing requesters and transferred routines stay hidden.

References resolve only against the owner's workspace and matching inbox sender,
recipient and requester. Owner-bound task reads supply execution and pending
approval state without returning task results, grants or continuations. Missing,
pruned or unreadable evidence stays unknown. A kept Hearth delivery proves only
storage in Inbox; neither queue admission nor a completed task proves transport
acceptance or human receipt. Delivery remains unknown without evidence.

The web page shares `ScheduleHistory` for both sources. Recurrence and overlap
remain with the existing schedulers; no merged scheduler or new event ledger is
introduced. See aide decision `routine-occurrence-history`.

Hearth schedule jobs carry an occurrence instruction: execute the saved request
now rather than creating another schedule. Their inbox sender selects the existing
owner notification outbox on completion. Classified owner-written occurrences
retain the same private audience and exposure as ordinary Hearth jobs. A failed
tool receipt leaves the occurrence failed even when the model ends with a reply;
task-history enrichment preserves that failure. Schedule snapshots derive status
from the latest kept job and clear the next run of an exhausted one-off. Coming up
also reads owner-authorised bot routines and omits exhausted Hearth one-offs.

Chat one-off reminders join the owner-authorised routine-history projection with
source `commitment`. The existing chat receipt index supplies their titles and
due times without exposing prompts or execution claims. Jobs and Schedules list
pending reminders as coming up, then show done or failed outcomes; chat receipts
use the same outcome. The Jobs time and hob filters apply to these finished rows.

### Managing schedules

Hearth schedule titles reopen the existing builder with the saved job and timing.
`POST /v1/hearth/schedules/{id}` with `action: edit` validates the same job and
cadence as creation and changes only editable fields, preserving history and pause
state. Deletion uses the existing owner-scoped `delete` action after confirmation.

Bot routines use the same editor from Schedules and the hob's Routines pane.
`PUT /v1/bots/{id}/routines` edits name, prompt, schedule and target bot;
`DELETE` removes the routine. Both require the source bot's human owner and the
routine's matching requester, when present, as the chat tools do. A target bot
must belong to that same owner. System handlers are refused. Edits use the
existing revision CAS and retain restrictions and history. Deletion uses the
same read-authorise-delete path as `schedule_delete`. Mutation failures are
logged and returned as fixed messages.

Chat time-zone defaults read the owner's encrypted replicated workspace record
before falling back to user preferences, cluster default and UTC. Compute nodes
do not need a live Hearth gateway. The agent resolves the zone before creating
the tool identity on fresh and resumed turns; explicit request zones still win.

```mermaid
flowchart LR
    Settings[Saved workspace time zone] --> Replica[Owner's replicated workspace]
    Replica --> Resolve[Resolve chat time zone]
    Resolve --> Identity[Tool turn identity]
    Identity --> Schedule[schedule_create or schedule_update]
    Explicit[Explicit time zone] --> Schedule
```
