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
- `DELETE /v1/chat-turns/<id>`: explicit Stop. Cancels the runner and retains a
  cancellation receipt; already performed external effects are not undone.

Authentication and cookie CSRF checks apply to every route. IDs are scoped to the
authenticated owner. Bot ownership is checked on submission and retrieval,
including through `QueryConsole` on remote backends. Browser logout cancels its
outstanding execution; credential expiry and gateway shutdown also bound it.
Network reconnects never resubmit a message. A lost creation response can safely
be retried with the identical request ID.

## Optional clarification in private bot chat

This section covers the web API. [Private Telegram and Slack questions](../docs/configuration/channels.md#private-clarification-questions)
use separate gateway checkpoints and release the worker while waiting.

Pass `allow_questions: true` on creation to let a local bot ask one question
during this turn. The setting participates in request ID conflict checks.
The bot's tool policy must allow `ask_user`. Explicit `/task` commands,
background work, remote runners and the single-assistant console do not
receive the callback.

While the state is `waiting` and the event is `needs_answer`, display the
`clarification` object's `question`, optional `reason` and up to four
`options` as plain text. Its `id` and `expires_at` come from the gateway.
The original call occupies its active chat slot for up to five minutes,
bounded by the remaining turn and login lifetime. Stop or expiry ends
the turn without inferring an answer. Earlier effects remain in place.

Send `POST /v1/chat-turns/<id>/answer` with `{question_id, answer_id, text}`.
Use the question ID and a fresh client ID in the same format as a turn ID.
Text must be nonblank and at most 2,000 characters. The body limit is 16 KiB.
The gateway checks current bot access and records the answer before waking
the tool. An identical retry returns the same acknowledgement. Competing or
late submissions return 409. The receipt is available as `clarification.answer`
on the retained turn. An answer supplies information to the original call.
It grants no permissions or extra budget. Continue polling for the result
or a separate approval request.

## Persistence and bounds

When browser-session persistence is configured, the gateway stores encrypted
turn records in `auth/chat-turns/` beside its browser-session file. A private
node-local journal key and atomic mode-0600 record writes protect the stored
messages/results. Creation is persisted before execution begins; results and
pending confirmations are persisted before being served to reconnecting clients.
The browser stores no transcript or bearer credential in localStorage.

The journal retains up to 128 records for 24 hours, at most 512 KiB per record,
with 16 concurrent turns globally and four per owner. There is one active turn
per owner/conversation and a 15-minute execution ceiling, additionally bounded
by credential expiry and existing runner budgets. Expired records are reaped on
admission or startup. Capacity failures happen before execution.

This journal belongs to the web gateway, including when execution is proxied to
another node through `ChatConsole`. Reconnect to the same gateway. It is not a
replicated work queue or cross-gateway failover mechanism.

On a gateway restart, completed results remain readable. Unfinished records are
marked interrupted and **never automatically executed again**: their external
effects may already have occurred. The console directs the person to inspect the
recorded conversation before starting new work. A backend disconnect is likewise
reported as an interrupted reply rather than a silent empty message.
