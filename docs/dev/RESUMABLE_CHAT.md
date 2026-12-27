# Resumable console chat

The browser creates a server-owned turn with `POST /v1/chat-turns`. Refreshing,
closing the tab, mobile suspension, or losing a polling connection does not cancel
execution. The console finds the latest turn for its conversation on reopening and
polls its retained state. Bot chat and the single-assistant console use the same
lifecycle. Legacy `/v1/messages` and bot SSE endpoints retain their existing
request-bound behavior for other clients.

## HTTP contract

- `POST /v1/chat-turns`: `{id, bot, message}` or `{id, session_id, message}` for
  single-assistant chat. Returns `202` with the retained turn. An identical request
  ID under the same authenticated owner is idempotent; changed content conflicts.
- `GET /v1/chat-turns?bot=<id>`: latest retained turn for this owner and bot.
  Single-assistant chat uses `session_id=console` and an empty bot.
- `GET /v1/chat-turns/<id>`: state, latest event, public payload, timestamps and
  submitted message. States are running, waiting, completed, failed, cancelled,
  and interrupted.
  Interrupted turns include `checkpoint_available: true` when a private execution
  snapshot exists. `checkpoint_uncertain: true` means another tool batch began
  after that snapshot without a durably recorded completion. These flags also
  appear in discovery; neither flag grants execution authority.
- `DELETE /v1/chat-turns/<id>`: explicit Stop. Cancels the runner and retains a
  cancellation receipt; already performed external effects are not undone.
- `POST /v1/chat-turns/<id>/resume`: continues an interrupted turn from its
  saved checkpoint, answering `202` with the turn JSON in state `running`.
  Refusals are `409` with a fixed message (not interrupted, no checkpoint, an
  action may have run after the checkpoint, the attached files are gone, the
  record is too close to expiry, or this node runs turns remotely); an unknown
  turn is `404`, and an unusable checkpoint `500` with a fixed message that
  fails the turn. The claim consumes the checkpoint, so a retry never replays
  it; a resumed turn keeps the saved spend and only ever narrows restrictions.
  If a newer message starts in the conversation before the resumed run holds
  it, or the shared transcript holds a message newer than the one the turn
  started from (one answered through another gateway node), the resumed run stops instead of
  continuing a stale transcript. It also stops when the shared transcript cannot be
  read, since the local cache cannot show that nothing newer exists. Calls that ran before the interruption are
  reported as attempted with an unknown outcome, since their results were not
  saved.

Authentication and cookie CSRF checks apply to every route. IDs are scoped to the
authenticated owner. Bot ownership is checked on submission and retrieval,
including through `QueryConsole` on remote backends. Browser logout cancels its
outstanding execution; credential expiry and gateway shutdown also bound it.
Network reconnects never resubmit a message. A lost creation response can safely
be retried with the identical request ID. The gateway's own refusal of a resume
(400, 401, 403, 404 or 409) triggers one read-only check: a strictly newer snapshot
is adopted, including a reply completed in another tab, while an unchanged
checkpoint keeps the refusal error and Resume hidden. Any other failure, such as
a lost response or a proxy's 408 or 504, triggers up to six read-only checks, with
backoff starting at 1.2 seconds and doubling (about 38 seconds in total). The
browser never retries the resume POST. A strictly newer snapshot ends these
checks early and is followed in any state; older snapshots are ignored. If the
checks end with an unchanged snapshot as the last usable read, the browser shows
it and offers Resume according to the server's checkpoint state.

Stop pressed while the resume POST or its checks are pending is remembered and
applied when the same turn is observed running or waiting. If no usable read
succeeds, Resume stays hidden, an explicit error says the resume could not be
confirmed (and that Stop was not applied if pressed), and ordinary discovery is
allowed to read again with its usual backoff. Unmounting stops the checks.

## Persistence and bounds

When browser-session persistence is configured, the gateway stores encrypted
turn records in `auth/chat-turns/` beside its browser-session file. A private
node-local journal key and atomic mode-0600 record writes protect the stored
messages/results. Creation is persisted before execution begins; results and
pending confirmations are persisted before being served to reconnecting clients.
The browser stores no transcript or bearer credential in localStorage.

The journal retains up to 128 records for 24 hours, at most 512 KiB of public state per record,
with 16 concurrent turns globally and four per owner. There is one active turn
per owner/conversation and a 15-minute execution ceiling, additionally bounded
by credential expiry and existing runner budgets. Expired records are reaped on
admission or startup. Capacity failures happen before execution.

For local execution, each completed tool batch can add a private continuation of
up to 2 MiB before JSON encoding to the encrypted record. The existing 512 KiB
public record bound remains separate. The snapshot contains messages, spent
budgets, restrictions and provenance, and never appears in public turn payloads.
It is replaced atomically with the rest of the journal. Completion, failure,
explicit Stop and a newer message in the same conversation remove it; expiry
removes the whole record. The run retires its checkpoint before any reply is
recorded, so a recorded reply is never replayed. A checkpoint write or size
failure after the tool batch allows the turn to continue without a resumable
checkpoint, since the checkpoint was already retired before any tool ran. If a
final result or Stop cannot be saved, the stored record is removed so a restart
cannot offer its older checkpoint. Remote
console and remote runner RPCs do not carry this context-only sink.

This journal belongs to the web gateway, including when execution is proxied to
another node through `ChatConsole`. Reconnect to the same gateway. It is not a
replicated work queue or cross-gateway failover mechanism.

Only a gateway shutdown or crash leaves a turn interrupted; a timeout, expired
credentials or a lost lease fail it. On a gateway restart, completed results
remain readable. Unfinished records are marked interrupted and **never automatically executed again**: their external
effects may already have occurred. The console directs the person to inspect the
recorded conversation before starting new work. A backend disconnect is likewise
reported as an interrupted reply rather than a silent empty message.

Resume above is the explicit owner-triggered recovery: it re-resolves the saved
request's authority before claiming, retains the strictest saved restrictions,
charges the saved spend against the resuming node's current caps and rechecks
policy. It refuses uncertain effects instead of replaying tools. Continue still
sends the existing follow-up message; it does not load private execution state.
The uncertainty flag records the post-checkpoint batch gap, not proof that every
earlier tool succeeded or that a later provider call incurred no cost.
