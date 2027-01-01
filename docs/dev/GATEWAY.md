# lobslaw — Gateway (channels)

The gateway is the user-facing edge. It turns inbound REST / Telegram traffic into `compute.ProcessMessageRequest` calls on the agent loop, then turns the agent's response back into a channel-appropriate reply (JSON, or a Telegram message with inline buttons).

Four packages cooperate:

- `internal/gateway` — the REST server (`Server`), the Telegram webhook handler (`TelegramHandler`), and the confirmation registry both channels share (`Prompts`, with an in-memory and a raft-backed implementation).
- `internal/gateway/ui` — the embedded browser console. `go:embed` of a Vite build; `Handler` returns `ErrNotBuilt` when `make web` has not run.
- `pkg/auth` — JWT validation (`Validator`, `ExtractBearer`) used by the REST server to authenticate inbound requests.
- `internal/compute` — the agent loop, tool registry, executor, budget, and mock/real LLM providers the channels drive. The gateway package does not import it.

The agent loop knows nothing about HTTP or Telegram. Each channel is a thin adapter that translates inbound transport into an internal request.

---

## Request flow — REST

Empty or blank `DefaultScope` requires authentication, including on loopback.
`AllowRemoteAnonymous` only relaxes the peer check for a non-empty anonymous scope.
`lobslaw init` accepts explicit asymmetric issuer/JWKS inputs; otherwise it disables
the gateway and omits REST unless `--anonymous-rest` enables loopback development access.
REST is the gateway's base HTTP surface: omitting its channel entry alone does not disable it.

```mermaid
sequenceDiagram
  autonumber
  participant Client
  participant Server as gateway.Server
  participant Auth as pkg/auth.Validator
  participant Runner as turn.Runner
  participant Prompts as gateway.PromptRegistry

  Client->>Server: POST /v1/messages<br/>Authorization: Bearer <jwt> or Cookie
  Server->>Server: MaxBytesReader(1MB) + JSON decode
  alt cookie login session
    Server->>Server: lookup opaque session, CSRF Origin check
  else Bearer JWT
    Server->>Auth: Validate(token)
  end
  alt missing/invalid + (RequireAuth or strict default scope)
    Server-->>Client: 401
  else ok
    Server->>Runner: Run(req with Claims)
    alt resp.NeedsConfirmation
      Runner-->>Server: resp
      alt JSON response (no usable SSE stream)
        Server->>Server: release session, register no prompt
        alt anonymous caller
          Server-->>Client: 409 needs_confirmation, streaming_required=true, authentication_required=true, reason<br/>Retry with Bearer token and SSE
        else authenticated caller
          Server-->>Client: 409 needs_confirmation, streaming_required=true, reason<br/>Retry with Accept: text/event-stream and authentication
        end
      else anonymous SSE caller
        Server-->>Client: final needs_confirmation with reason; approval requires authentication
      else authenticated SSE with Prompts configured
        Server->>Prompts: Create(..., RaisedFor=claims.UserID)
        Prompts-->>Server: Prompt{ID,...}
        Server-->>Client: SSE needs_confirmation with prompt_id
        Server->>Prompts: List owner decisions for Home and Requests
        Server-->>Client: Waiting decisions with Approve and Deny
        Server->>Server: Push owner-bound Telegram notice
        Client->>Server: POST /v1/prompts/id/resolve
        Server->>Runner: Resume with one-shot approval
        Runner-->>Client: final reply
      else SSE without Prompts configured
        Server-->>Client: final reply with confirmation reason
      end
    else plain reply
      Runner-->>Server: resp
      Server-->>Client: 200 {reply, tool_calls, budget}
    end
  end
```

An authenticated SSE client can poll `GET /v1/prompts/<id>` for state and confirms via `POST /v1/prompts/<id>/resolve` with `{"approve": bool}`. The caller must own the prompt even when authentication is optional. Anonymous callers must authenticate to approve.

A JSON client cannot answer a prompt, so a turn that needs confirmation returns HTTP 409 at once with `status: "needs_confirmation"`, `streaming_required: true`, the reason and the `turn_id`. Anonymous callers also receive `authentication_required: true` and must retry with a bearer token and `Accept: text/event-stream`. No prompt, timer or continuation is created, and the conversation gate is released. A ui-web node forwarding to a compute backend behaves the same once both run a version with `ChatConsoleRequest.json_response`: the forwarding node passes the caller's JSON response mode in it, so the backend raises no prompt, and the forwarding node answers with this same 409. Until then the caller waits for the prompt to expire and gets 200 only where the compute node still raises one, which needs prompt storage configured: a compute node from before this change raises one for any caller, and an upgraded one behind an older ui-web node only for an authenticated caller. Otherwise the confirmation comes back at once, and an upgraded ui-web node answers it with this 409 while an older one answers 200. Upgrade compute nodes before ui-web nodes, so each ui-web node gives the 409 as soon as it is upgraded. Earlier actions may already have run, so check them before retrying. Authenticated console streams and retained turns keep the confirmation loop; anonymous streams end immediately with the reason and authentication guidance. See the [REST response example](../user/configuration/channels.md#rest).

### Routes

User-data routes (`/v1/*` except login's Bearer exchange) return **401** when `RequireAuth` is set and the caller has no valid JWT or login cookie. `/healthz` and `/readyz` stay public. Telegram and inbound webhooks keep their own secrets.

| Method + Path | Purpose | Status codes |
|---|---|---|
| `POST /v1/uploads` | Authenticated raw image/audio upload; returns owner-bound staging ID | 201, 400, 401, 413, 415, 429, 500, 503 |
| `POST /v1/messages` | Main user entry — sends a message to the agent | 200, 400, 401, 403 (cookie CSRF), 409 (JSON confirmation needs SSE), 500, 503 (no agent) |
| `GET  /healthz` | Liveness — process alive | 200 |
| `GET  /readyz` | Readiness — server bound + agent configured | 200, 503 |
| `GET /v1/prompts/` | Owner-visible waiting chat decisions, without execution continuations | 200, 401, 503 |
| `GET  /v1/prompts/<id>` | Fetch prompt state | 200, 401, 404, 409 (expired) |
| `POST /v1/prompts/<id>/resolve` | Approve/deny a confirmation | 200, 400, 401, 404, 409 |
| `GET /v1/hearth/routine-history` | Owner-authorised Hearth and bot occurrence histories, with referenced execution and approvals | 200, 401, 503 |
| `GET  /v1/plan` | Upcoming commitments + scheduled tasks | 200, 401, 405, 500 |
| `GET`, `POST /v1/bots/<id>/review-responsibilities` | List or create a Hob's review responsibilities and their discovery schedules (owner only; new ones are always shadow) | 200, 201, 400, 401, 403, 500, 503 |
| `GET`, `PATCH`, `DELETE /v1/bots/<id>/review-responsibilities/<rid>` | Read, edit or retire one and its schedule at its current `revision` (`?revision=` on delete) | 200, 204, 400, 401, 403, 404, 409, 500, 503 |
| `POST /v1/bots/<id>/review-responsibilities/<rid>/mode` | Cut over (shadow to active) or roll back with `{mode, reason, revision}` | 200, 400, 401, 403, 404, 409, 500, 503 |
| `GET /v1/bots/<id>/review-responsibilities/<rid>/decisions` | Read-only retained shadow decisions of one responsibility (newest 200, newest first), owner only | 200, 401, 403, 404, 405, 500, 503 |
| `GET /v1/bots/<id>/review-responsibilities/<rid>/mode-history` | Read-only recorded mode changes of one responsibility (newest 64, newest first), owner only; empty below data contract 14 | 200, 401, 403, 404, 405, 500, 503 |
| `GET  /v1/capabilities` | Discovery flags (does not grant access) | 200, 401 |
| `POST /v1/session` | JWT → opaque login cookie | 200, 401, 403 (not enrolled) |
| `GET  /v1/session` | Current login identity: `user_id`, the stable identity, and `display_name` when the enrolled user has one | 200, 401 |
| `DELETE /v1/session` | Revoke cookie + cancel tracked streams | 200, 401, 403 |
| `GET  /` | Embedded SPA when FunctionUIWeb is on and assets were built | 200, 404 |
| `POST /telegram` | Telegram webhook (if `Telegram` configured on the server) | 200, 401 |

A table-driven test walks every `mux.Handle*` path literal in this package. A new route that is not classified there fails CI.

### Auth modes

The `RESTConfig` `JWTValidator` + `RequireAuth` pair gives four regimes for **Bearer** tokens:

| Validator | RequireAuth | Behaviour |
|---|---|---|
| configured | false | Valid JWT → use its scope. Missing/invalid → fall back to `DefaultScope` with a warn log. Good for localhost + reverse-proxy-terminated deployments. |
| configured | true | Reject missing/invalid with 401. Use the token's scope on success. Good for internet-reachable deployments. |
| nil | false | Everyone gets `DefaultScope`. Good for trusted environments / development. |
| nil | true | **Fail-closed.** Every request 401. Intentional: "I asked for auth but provided no validator" is an operator error that shouldn't silently allow traffic. |

A `DefaultScope` of `denied`, `deny`, `none` or `reject` requires authentication
even when `RequireAuth` is false; matching ignores case and surrounding whitespace.
Telegram and Slack reject unmapped senders for these fallback values, or for an
empty or whitespace-only fallback. Empty or whitespace-only channel mappings
reject the sender without using the fallback.

Validated tokens with a missing `scope` claim default to `DefaultScope` rather than an empty string.

Identity is never taken from the JSON body. JWT `sub` is resolved through `identity.Resolver` and `[[user.channels]]` (`type = "rest"`, `address = <jwt sub>`) onto `[[user]].id`. Display-name changes do not change that id.

### Service inbox authentication

`Server.Handler` puts `serviceBoundary` ahead of the complete mux, including
public endpoints, embedded console assets and routes with their own secrets.
A recognised service bearer cannot reach JWT validation, cookie exchange, typed
console forwarding or a websocket upgrade. `authenticate`, `authenticateRequest`
and the login JWT exchange also reject service credentials independently.
JWT subjects cannot occupy the reserved `service:` namespace.

`ResolveGatewayServices` validates names, explicit grants and secret references
at load. Only SHA-256 digests enter the runtime credential table. Authentication
hashes the presented token and uses `subtle.ConstantTimeCompare` on every
fixed-size candidate, including misses, without an early exit. Refusals use a
generic 403; structured audit logs retain service, bot, kind and reason only.
The service inlet decodes the existing bounded inbox input and checks both lists
before creating any item. The existing queue validates body and subject limits.

Each service has a mutex-protected fixed window (60 posts per minute), returning
429 and a rounded-up Retry-After. `ReloadGatewayServices` resolves a complete
replacement table before swapping it under the gateway lock. Unchanged entries
retain their windows. A request rechecks its entry after decoding and holds a
read lock through admission, so an old authentication snapshot cannot outlive a
completed reload. The config watcher applies this slice live; other gateway
changes still report that they require restart. Invalid reloads keep the old table.

```mermaid
flowchart TD
    Request[HTTP bearer request] --> Digests[Compare every service token digest]
    Digests -->|no service match| Human[Existing user or route authentication]
    Digests -->|service match| Route[Exact inbox POST, no upgrade]
    Route -->|anything else| Deny[403 forbidden]
    Route --> Grants[Exact bot and kind grants]
    Grants -->|refused| Deny
    Grants --> Window[Per-service fixed window]
    Window -->|exhausted| Limited[429 with Retry-After]
    Window --> Live[Recheck current credential under reload lock]
    Live --> Inbox[Admit untrusted service item]
    Reload[Config watcher: resolve and replace table] --> Live
    Inbox --> Worker[Bot principal, empty roles and scope, shared audience]
```

Service work is admitted locally; a console-only node returns unavailable rather
than asserting a service as a human over ConsoleService. The inbox storage guard
requires active contract 8 before service admission so exposure cannot be
silently stripped. See [Bots](BOTS.md#service-origin-inbox-work) for attribution
and the approval-owner distinction.

### Web login sessions

Browser clients exchange a JWT for an opaque HttpOnly `SameSite=Strict` cookie (`lobslaw_login`). There is no self-signup: `POST /v1/session` requires the JWT subject to match an operator-declared `[[user]]`. Web login copies `[[user]].roles` onto the session and **does not** grant `role:operator` from the JWT. Cookie-authenticated unsafe methods also check `Origin` against the request host. Tabs share the cookie, so the console names the account each page belongs to in `X-Hob-Account`; if another account has signed in since, the request is refused with **412** and the page starts again. A client that sends no such header is not checked. `DELETE /v1/session` drops the cookie and cancels any in-flight REST streams bound to it. Login sessions are in-memory; a restart means presenting the JWT again.

One-time codes are another enrollment credential. `POST /v1/session/code` requires a valid enrolled Bearer JWT and only mints for that same account. There is no agent-callable minting API or `console_code` tool: inherited operator roles are not human enrollment proof, and credentials must not enter model context. Turn identities are refused at the HTTP minting boundary; retired tool calls are excluded from model tool exposure and dispatch, including coordinator tasks and resumed turns. No HTTP login path trusts `RemoteAddr` as a user identity. Code redemption carries no attempt limit: the code length bounds online guessing, and a per-window wrong-code counter only warns operators, so rotating source addresses or forwarded headers cannot lock anyone out. Minting replaces the user's previous code and removes expired codes.

```mermaid
flowchart LR
    Human[Human CLI with enrolled JWT] --> Mint[POST /v1/session/code]
    Mint --> Verify[Validate JWT and bind enrolled account]
    Verify --> Code[Return one-time code to human]
    Code --> Browser[Browser code redemption]
    Browser --> Cookie[HttpOnly login cookie]
    Agent[Agent or task with inherited roles] --> Deny[No credential tool or minting API]
```

Bot data and chat routes check the bot's explicit human owner; listing filters inaccessible records. Transcript reads authorize the stored session participant, or the owning bot for bot-channel sessions. Settings PATCH requires the editor's `revision` and returns 409 on a stale form. Bot chat holds the conversation gate across Load → Run → approval/resume → Append; heartbeat shutdown is joined before the handler returns.

### Capabilities

`GET /v1/capabilities` (authenticated) reports `{enabled, authorised, configured, available}` for `compute`, `compute-teams`, and `ui-web`. Discovery does not grant access. Bot/group registries require `FunctionComputeTeams` on the serving compute backend (`--compute-teams` or `[compute-teams].enabled`); a web-only node forwards those routes without enabling local teams. Channel handlers set `turn.Request.BotID` via `TeamRouter` and do not import `internal/compute`. `ui-web` is true when the console handler is mounted. The SPA hides team chrome when teams are off rather than inventing a default team.

A ui-web node without local compute calls `[ui-web].backend` through peer-only
`ConsoleService.QueryConsole`, `MutateConsole` and streaming `ChatConsole` RPCs.
Queries, mutations, results and chat events are closed protobuf oneofs with
resource-specific messages. No method, URL, opaque JSON body, HTTP status or SSE
frame crosses gRPC. Browser HTTP is decoded on the web node; the backend's local
adapters reuse the existing REST ownership, revision and audit logic. A peer
cannot select a handler outside the typed operation set. Login, credentials and
static assets have no peer operation.

The web node authenticates the user and checks cookie CSRF before asserting
claims plus a canonical principal. The backend verifies the node certificate,
rejects operator certificates and claims/principal disagreement, and independently
checks target ownership. Records, conversation gates and pending prompts stay
together on the backend, including when the web node has no memory function.
Capability discovery reads the backend's gates: an initial outage returns 503;
after discovery an outage preserves known enabled/configured flags with
availability false. It never invents disabled features from a failed probe.

Durable task queries/decisions reuse the owner-facing messages and service from
[TASK_APPROVALS.md](TASK_APPROVALS.md). The console overwrites request owners with
the verified principal; no execution-claim operation is exposed. The backend
invokes its shared `TaskApprovalAPI`, so the worker retains responsibility for
scheduling ready tasks. Legacy `ConsoleForward` clients are no longer supported;
upgrade the web node and its console backend together.

Learned-content review is a separate typed console operation set:
`QueryConsole.learned_reviews`, `QueryConsole.learned_review` and
`MutateConsole.decide_learned_review`. Local REST and remote console backends
both call `node.learnedReviews`, the same human-review service as Telegram.
`GET /v1/learned-reviews`, `GET /v1/learned-reviews/{id}` and
`POST /v1/learned-reviews/{id}/decide` require authentication; cookie decisions
also require the normal Origin check. The service checks `command:exec learned`
policy and explicit authorship/ownership on every call. A human may review their
own records and proposals authored by their own live bots; an operator role does
not grant cross-owner review.

The inspection response includes full current and pending content, reference
files, rationale, source turns, revision and digest. It also carries `warnings`,
fixed sentences from a scan of the text not yet in use, `outside_content`, true when
that text is known to draw on outside content, and `origin` (`review`, `job` or
`unknown`). Lists do not scan, so they leave `warnings` empty. Decisions carry only the
inspected revision/digest and explicit approve/reject choice; identity never
comes from the body. This API uses generated protobuf JSON names and decimal
string revisions like task approvals. Digest/revision conflicts return 409 and
require fresh inspection. The response preserves the review service's actual
activation result, including pending materialisation and activation failures.
Approving a task is not approval to activate a learned skill.

The console's Learned proposals link polls this policy-filtered list and displays
the awaiting-review count in both team and single-assistant layouts. It remains
reachable if the review service is unavailable. Configured outbound notices also
name the console review page; compute-only console backends receive the notice
service as well as the learned-review service.

```mermaid
sequenceDiagram
  participant Human as Human owner
  participant Web as Console HTTP
  participant Peer as Typed ConsoleService
  participant Review as node.learnedReviews
  participant Store as SelfTaughtStore / Raft
  participant Skills as Materialiser / registry
  Human->>Web: List and inspect learned proposal (authenticated)
  Web->>Peer: learned_reviews / learned_review (verified identity)
  Peer->>Review: List / Get with human claims
  Review->>Review: Check learned policy and author or bot ownership
  Review-->>Human: Complete content, files, revision and digest
  Human->>Web: Explicit approve/reject of inspected content
  Web->>Peer: decide_learned_review (revision, digest, choice)
  Peer->>Review: Decide with verified human claims
  Review->>Store: DecideReviewed (revision + digest + author CAS)
  alt conflict
    Store-->>Human: 409; reload and inspect again
  else approved skill
    Review->>Skills: Materialise and check installed reviewed content
    Review-->>Human: Actual active / pending / failed activation receipt
  else rejected
    Review-->>Human: Archived proposal or unchanged approved version
  end
```

`AgentService` remains the remote `turn.Runner` transport. Both RPC services reject operator certificates and unidentified callers: only node peers may assert a user. Remote resume transfers the exact action/resource approval once, consuming the local context grant and reconstructing its one-shot counterpart on the compute node.

### Web console

FunctionUIWeb (`--ui-web` / `[ui-web].enabled`) mounts the SPA on the REST listener via `Server.RegisterConsole`. It does **not** rewrite to compute. A ui-web node without FunctionCompute must set `[ui-web].backend` to a compute node's cluster gRPC address or boot fails. A binary built without `make web` logs a warning and stays up.

A non-loopback bind with the console mounted refuses to start unless `[auth] require_auth = true`. Loopback is exempt so a laptop console can run without a JWT issuer.

```mermaid
sequenceDiagram
  autonumber
  participant Browser
  participant SPA as embedded SPA
  participant Server as gateway.Server
  participant Runner as turn.Runner
  participant Compute as Backend ConsoleService

  Browser->>Server: GET /
  alt console mounted
    Server-->>Browser: index.html (no-cache)
    Browser->>SPA: boot
    SPA->>Server: GET /v1/session (cookie)
    alt 401
      Browser->>Server: POST /v1/session Authorization Bearer JWT
      Server-->>Browser: Set-Cookie lobslaw_login
    end
    SPA->>Server: GET /v1/capabilities
    alt compute.available false
      SPA->>SPA: unavailable, records stay
    else compute-teams.enabled
      SPA->>SPA: load teams; empty is empty, 5xx is unavailable
    else
      SPA->>SPA: single-assistant chat
    end
    SPA->>Server: POST /v1/messages Accept text/event-stream
    alt runner nil
      Server-->>SPA: 503
      SPA->>SPA: unavailable, not deleted
    else remote backend
      Server->>Compute: ChatConsole (verified claims + principal, typed message)
      Compute->>Compute: Authorize target and acquire conversation gate
      Compute-->>Server: Stream typing / needs_confirmation / final
      Server-->>SPA: SSE events
      SPA->>Server: Approve prompt
      Server->>Compute: MutateConsole.resolve_prompt (typed owner decision)
    else
      Server->>Runner: Run
      Runner-->>SPA: SSE typing / interim / final
    end
  else
    Server-->>Browser: 404
  end
```

Each active login stream has a distinct registration. Finishing one stream
removes only that registration; logout atomically revokes the session and cancels
every remaining stream, including gRPC-backed turns. A registration racing after
revocation is cancelled immediately. The browser also aborts all active fetches
on logout and suppresses callbacks after cancellation.

Model Markdown images render as explicit links, never `<img>` elements: neither
external nor same-origin image URLs may issue requests just because a reply was
rendered. Durable bot replies carry typed transcripts and per-attempt receipts,
serialised with protobuf JSON identically on local and remote SSE. Only the
runner's `executed` status proves dispatch; it is not proof of successful external
effects. Requested calls, refusals, approval/budget pauses and unknown outcomes
are displayed distinctly. Historical inbox names without per-call evidence stay
labelled attempts. Task detail links and room history expose completed resumed
work without replacing full coordinator transcripts with summary-only messages.

---

## Request flow — Telegram

```mermaid
sequenceDiagram
  autonumber
  participant TG as Telegram
  participant Handler as gateway.TelegramHandler
  participant Gate as TurnGate + cluster lease
  participant History as conversationLog
  participant Agent as compute.Agent
  participant Prompts as gateway.PromptRegistry

  TG->>Handler: POST /telegram<br/>X-Telegram-Bot-Api-Secret-Token: <secret>
  Handler->>Handler: constantTimeEq(header, WebhookSecret)
  alt mismatch
    Handler-->>TG: 401
  else ok
    Handler->>Handler: firstSeen(update_id) — dedup
    alt duplicate
      Handler-->>TG: 200 (silent drop)
    else edited_message
      Handler->>Handler: Check original message date against edit window
      alt outside window
        Handler->>Handler: Debug log; no agent call
      else inside window
        Handler->>Handler: Resolve scope and identity
        Handler->>Gate: Queue without folding or cancelling the running turn
        Gate-->>Handler: Admission after running turn appends and releases
        Handler->>History: Load and exclude superseded turn; retain unaffected summary
        Handler->>Agent: Run edited text or caption with same turn id
        Agent-->>Handler: Response
        Handler->>History: Supersede whole turn using existing session append entry
        Handler->>TG: sendMessage with reply_to_message_id
        Handler->>Gate: Release
      end
    else new
      Handler->>Handler: resolveScope(user) via UserIDScopes / UnknownUserScope
      alt empty mapping or unmapped user + rejected fallback
        Handler-->>TG: 200 (silent drop)
      else
        Handler->>Agent: RunToolCallLoop(req)
        alt NeedsConfirmation && Prompts configured
          Agent-->>Handler: resp
          Handler->>Prompts: Create(turn, reason, "telegram", TTL)
          Prompts-->>Handler: Prompt{ID}
          Handler->>TG: sendMessage + reply_markup.inline_keyboard<br/>[Approve|Deny] with callback_data "prompt:<verb>:<id>"
          Handler-->>TG: 200
        else plain reply
          Agent-->>Handler: resp
          Handler->>TG: sendMessage(text)
          loop generated attachments
            Handler->>Handler: Read at most 50,000,001 artifact bytes
            alt artifact exceeds 50 MB
              Handler->>TG: sendMessage with upload-limit refusal (turn context)
            else within limit
              Handler->>TG: Multipart upload (turn context)
            end
          end
          Handler-->>TG: 200
        end
      end
    end
  end
```

Telegram artifact delivery buffers at most 50,000,001 artifact bytes plus multipart
headers, independently of attachment size metadata. Files over the 50 MB
(50,000,000-byte) ceiling are refused before an upload request starts, with a
message naming the file and limit; later attachments are still attempted. Both
ordinary and approval-resumed turns pass their context to uploads so turn
cancellation reaches the HTTP request.

### Message edits

`edited_message` enters `handleEdit`, never `handleMessage`. The window is measured
from the original `date`, not the edit date: `gateway.telegram_edit_window` defaults
to `DefaultTelegramEditWindow` (15 minutes). Old edits produce a debug line and no
agent call. Text and captions use the same path; caption edits do not download the
media again. Edits bypass slash-command dispatch.

Edits use continuation admission so every queue mode waits for the running turn
and keeps the edit separate. The gate and cluster lease cover Load → Run →
Supersede. Single-message turn ids stay `tg-<message_id>`. Combined turns retain all
constituent ids joined with `+` in the existing opaque `turn_id` string. Edits of
either constituent are refused with a short reply and a debug log; edits whose
original turn is no longer available are also refused. Replay filters the replaced
turn and keeps the summary unless that turn intersects the summarised range or
no original message keys remain. Successful replies thread to the edited message,
using notification delivery when replying in a task notification thread.

Before replay, the registry expires pending or approved prompts for that session
and turn through its existing timeout path. A continuation rechecks its prompt
under the conversation gate before running, so an approval queued behind an edit
cannot resume superseded work. Expiry failure refuses the edit.

These changes add no replicated schema or contract: constituent ids remain an
opaque string older nodes already store and replay unchanged; prompt expiry uses
the existing prompt CLAIM entry, timed-out decision and revision guard. Summary
coverage is read from existing session messages into process-local metadata.

Both cache and durable store replace every message belonging to the old turn,
including tool calls and results. This changes the transcript, not actions already
performed. Durable replacement requires local leadership so the eviction scan
cannot be computed against a follower's stale state; failure retains the existing
best-effort cache behaviour. Polling remains leader-pinned. A follower webhook's
replacement is therefore process-local if its durable write is refused.

## Request flow — Slack

Socket Mode, so the connection is **outbound**: no route is mounted, no
ingress is opened, and there is no request signature to verify. The
handler runs alongside the HTTP server for its lifetime and is pinned to
the leader — Slack delivers each event to exactly one open connection,
so two connected nodes would split a conversation between them at
random.

```mermaid
sequenceDiagram
  autonumber
  participant Slack
  participant Sock as slackSocket (WSS)
  participant Handler as gateway.SlackHandler
  participant Gate as TurnGate + cluster lease
  participant History as conversationLog
  participant Agent as compute.Agent

  Handler->>Slack: apps.connections.open (app token)
  Slack-->>Handler: single-use wss:// url
  Handler->>Sock: dial
  Slack->>Sock: envelope {type, envelope_id, payload}
  Sock->>Slack: ack {envelope_id} — WITHIN 3s, BEFORE the turn
  Note over Handler: the ack cannot wait for the answer:<br/>Slack allows 3s, a turn takes 30-90s
  Sock->>Handler: dispatchEnvelope (own goroutine)
  alt events_api
    Handler->>Handler: wantsEvent — subtype, bot_id, own user
    Handler->>Handler: firstSeen(team:channel:ts) — dedup
    Handler->>Handler: isAllowedChannel / resolveScope
    Note over Handler: both refuse SILENTLY — a refusal<br/>announced in a room is speech in that room
    Handler->>Gate: Acquire conversation
    Handler->>History: Load
    Handler->>Slack: assistant.threads.setStatus (or a placeholder message)
    Handler->>Agent: RunToolCallLoop
    Agent-->>Handler: resp
    Handler->>History: Append new messages
    Handler->>Slack: chat.update — the status becomes the answer
    Handler->>Gate: Release
  else interactive
    Handler->>Handler: mayResolve — only the person asked may answer
    opt approved with a paused turn
      Handler->>Gate: Queue non-foldable continuation in every mode
      Gate-->>Handler: Local admission + cluster lease
      Handler->>Agent: ResumeFromConfirmation
      Agent-->>Handler: reply or further confirmation
      Handler->>History: Append resumed leg
      Handler->>Slack: Reply or confirmation blocks
      Handler->>Gate: Release
    end
  else slash_commands
    Handler->>Handler: CommandSet.Dispatch (policy-gated)
    Handler->>Slack: chat.postEphemeral
  end
```

### Three threads, three questions

Slack's threading model asks "which thread?" three times and the answers
differ. Conflating any two has produced a bug:

| | Where it points | A DM |
|---|---|---|
| `replyThread` | where the answer is posted | **empty** — a DM answers inline |
| `statusThread` | the assistant thread the status decorates | the user's own message |
| `conversationID` | the session the transcript is stored under | the channel |

`conversationID` is derived *from* `replyThread` rather than alongside
it. Read independently they disagreed on the first message of every
channel thread — the turn stored under `C1`, the follow-up under
`C1/<ts>` — and the bot could not remember the message that started the
thread it was standing in.

### Progress signal

`assistant.threads.setStatus` where it works: not a message, no trace,
cleared when the reply lands. It needs `assistant:write` **and** an
assistant thread, so it fails in a plain channel — expected rather than
exceptional, and every call treats failure as "fall back".

The fallback is one placeholder message rewritten in place, so a turn
leaves the thread with an answer rather than a trail of scaffolding.

### Reading Slack as a source

`slack_read_channel` / `slack_search` page `conversations.history`;
`search.messages` needs `search:read`, a user-token scope a bot cannot
hold. They are the only builtins with **no default-allow policy seed**
(`noSeedTools` in `wire_seeds.go`) — reading a workspace's conversations
is an operator decision, not something granted by running the binary.

`allowed_channels` is enforced at the **tool** boundary as well as the
event boundary. Enforcing only the latter would govern what the agent
hears while leaving what it can go and fetch wide open.

Bot messages are read, unlike on the event path. The loop risk lives in
`wantsEvent`, which still refuses to *answer* a bot; an alerts channel is
nothing but other bots, and content usually lives in an attachment
rather than in `text`.

### Callback query resolution

When the user taps a button:

```mermaid
sequenceDiagram
  autonumber
  participant TG as Telegram
  participant Handler as gateway.TelegramHandler
  participant Prompts as gateway.PromptRegistry
  participant Gate as TurnGate + cluster lease
  participant Agent as turn.Runner
  participant History as conversationLog

  TG->>Handler: POST /telegram<br/>{update_id, callback_query{id, data:"prompt:approve:<pid>"}}
  Handler->>Handler: auth + firstSeen
  Handler->>TG: answerCallbackQuery(id)  # stops the client spinner
  Handler->>Handler: parse callback_data "prompt:<verb>:<id>"
  alt data shape unknown
    Note over Handler: debug-log + ignore
  else
    Handler->>Prompts: Resolve(id, Approved|Denied)
    alt ErrPromptNotFound
      Handler->>TG: sendMessage("That prompt no longer exists.")
    else ErrPromptResolved
      Handler->>TG: sendMessage("That prompt was already resolved.")
    else ok
      Handler->>TG: sendMessage("Approved <what>." / "Denied.")
      opt approved with a paused turn
        Handler->>Gate: Queue non-foldable continuation in every mode
        Gate-->>Handler: Local admission + cluster lease
        Handler->>Agent: ResumeFromConfirmation(ctx + turn approval, continuation)
        Note over Agent: re-runs the APPROVED tool call and replaces<br/>the refusal in the transcript with its result
        Agent-->>Handler: reply (or a further confirmation)
        Handler->>History: Append resumed leg
        Handler->>TG: sendMessage(reply)
        Handler->>TG: Deliver attachments with byte ceiling and resumed context
        Handler->>Gate: Release
      end
    end
  end
```

### Approving has to run the thing

A paused turn's transcript ends with the assistant's tool call and a
tool-role result reading `tool invocation requires confirmation`.
Resuming used to replay exactly that, so the first thing the model saw
was its own call having been refused — and a model just told it was
refused does not retry, it explains the refusal. The approval was
recorded, the policy gate would have passed, and the command still never
ran.

So the resume re-executes the call the user approved (`pendingToolCall`
finds it by tool-call id at the tail of the transcript) and overwrites
the refusal with the real result, in place, before the loop continues.
Two things ride the resumed context to make that pass: `Budget.Relax()`
for the spend cap, and `compute.WithTurnApproval` for the policy gate —
the latter keyed on the operation from the PROMPT RECORD, never from the
callback payload.

### Update dedup

`firstSeen` stores each `update_id` with the time it was processed, reaping entries older than 5 minutes opportunistically on every call. This makes Telegram's retry-on-network-error semantics idempotent — the second delivery of the same update_id is silently dropped so the agent doesn't run twice.

For personal-scale deployments (tens of updates/minute) the O(n) per-call reap is fine. A much busier deployment would want an LRU.

### Webhook secret compare

`constantTimeEq` does a length-prefix-tolerant constant-time comparison. Unequal lengths still do a timed XOR of the first operand against itself, so attackers can't detect "right-length but wrong secret" vs "wrong length" via timing.

---

## Confirmation prompt flow

Channels talk to the `Prompts` interface. Two implementations exist:

| Implementation | Used when | Behaviour |
|---|---|---|
| `PromptRegistry` | the node hosts no raft | in-memory, per-process. A `time.AfterFunc` handles expiry. |
| `RaftPrompts` | anywhere raft is present | the record lives in Raft. Resolution is a CAS from `PENDING`, so first-writer-wins is cluster-wide. |

A conformance suite (`prompts_conformance_test.go`) runs both through the same contract, so swapping them does not change what a user sees.

Each prompt has:

- `ID` — random from `crypto/rand` (16 bytes → 32 hex chars).
- `TurnID` — the original agent turn this blocks on; threaded through for audit correlation.
- `Reason` — rendered to the user verbatim.
- `Channel` / `ChannelID` — where the resolution gets delivered. A node that did not ask the question needs `ChannelID` to reply to it.
- `SessionID` — the conversation the resumed leg is appended to.
- `Action` / `Resource` — the operation being confirmed, so a `session` or `always` answer records a grant that matches. Empty for a budget confirmation: spend is not an operation, and a button that silenced future budget warnings is the last thing an operator wants on that prompt.
- `Decision` — transitions once from `Pending` to `Approved` / `Denied` / `TimedOut`. First writer wins.
- `Scope` — `once` / `session` / `always`. Meaningless until `Decision` leaves Pending, and forced to `once` on a denial: "no, and never again" is not something any button offers.
- `Continuation` — the paused turn (see below).
- `KeepWaiting` — web chat decisions have no prompt expiry. Cancellation of the work closes them explicitly, with guidance to open the conversation and send the request again. The retained turn’s execution and credential deadlines still cancel the work.
- `DeliveryFailed` — a fixed console notice reports a failed Telegram send; transport details remain in WARN logs. A revision-checked update cannot overwrite an answer.
- `ExpiresAt` — for other prompts, after this the prompt times out. In-memory uses a timer; raft-backed closes it when a waiter notices, with a leader-pinned sweeper as the backstop for prompts nobody is waiting on.

### Registry semantics

| Method | Contract |
|---|---|
| `Create(NewPrompt)` | Register a new Pending prompt, carrying whatever the answering node needs. Returns the `Prompt`. |
| `Get(id)` | Snapshot of current state, or `ErrPromptNotFound`. Snapshot so external mutation can't corrupt the stored entry. |
| `Resolve(id, Approved\|Denied, scope)` | Atomic check-and-set — under `r.mu` in memory, a revision CAS in raft. Returns `ErrPromptNotFound`, `ErrPromptResolved` (already decided), or nil. Rejects `Pending` / `TimedOut` — those are internal transitions only. |
| `Wait(ctx, id)` | Blocks until the `resolved` channel closes (Resolve or timeout) or ctx cancels. Returns the final Decision or ctx.Err(). |
| `Reap()` | Sweeps non-Pending entries whose ExpiresAt is in the past. Pending entries are left to their timer; Reap never forces a transition. |

The atomicity of Resolve matters: a split lock would let multiple concurrent callers each pass the Pending check and each return nil, even though only one actually mutated state. The `TestPromptRegistryConcurrentResolveOnlyOneWinner` test pins this behaviour — exactly one goroutine sees `nil`, everyone else sees `ErrPromptResolved`.

### Approval scope

| Scope | Effect |
|---|---|
| `once` | This turn only. |
| `session` | A conversation-scoped grant in the replicated store, expiring after `security.session_grant_ttl` (default 24h) and revocable. Process-local only when no durable store is wired. |
| `always` | Mints a policy allow rule with `created_by = "approval:<prompt_id>"`. See [Policy Engine](../user/security/policy-engine.md) for the constraints on minting and `lobslaw policy approvals` / `revoke-approvals` for listing and undoing them. |

Telegram and Slack render one button per **available** scope; REST takes `{"approve": true, "scope": "session"}`. An unrecognised scope narrows to `once` — a typo must never widen a grant.

Availability is decided by the confirmation itself. A prompt whose `ConfirmationAction` /
`ConfirmationResource` are empty gets **Approve and Deny only**, and that is load-bearing in two
places: a budget confirmation is about spend rather than an operation, so there is nothing a
channel could offer to remember; and a shell command with no stable form — a pipeline, a compound
command, anything with a glob or `$` in it — is reported with an empty resource precisely so no
scope button appears. A button that minted nothing would be worse than no button, because it would
look like it worked.

Both channels name what they granted in the reply (`Approved — I won't ask about \`git status
--short\` again`). With a grant covering one command rather than a whole tool, a reply that only
said "this" would be asking the user to take the narrow reading on trust. Shared by both channels
via `alwaysGrantReply` / `sessionGrantReply` so the two cannot drift.

No scope can reach past the [hardline floor](../user/security/hardline-floor.md).

---

## JWT validator (pkg/auth)

Two validation modes, independently configurable — a deployment can enable either, both, or neither.

### HS256 (shared secret)

- `NewValidator(Config)` with `AllowHS256=true` + `HS256Secret=<≥32 bytes>`.
- Good for single-node / personal deployments where a shared secret between the token minter and the server is the simplest answer.
- Secret is pre-resolved; the caller translates `jwt_secret_ref` (e.g. `env:JWT_SECRET`) via the same resolver used for LLM API keys.

### JWKS (RS256/384/512, ES256/384/512, EdDSA)

- `NewValidator(Config)` with `JWKSURL="https://idp.example/.well-known/jwks.json"`.
- Keys fetched lazily on first validation, cached in memory, refreshed every `JWKSRefreshInterval` (default 10m).
- **Key rotation:** a token whose `kid` isn't in the cache force-refreshes once (rate-limited to `JWKSForceRefreshMin`, default 30s) — so an IdP rotation is picked up automatically without operator action, but a flood of bogus `kid` values can't DDoS the IdP through us.
- **Stale-beats-dead:** a refresh that HTTP-errors or returns malformed JSON leaves the existing cache intact and logs a warn. Auth stays up through transient IdP hiccups.
- Supported `kty`: `RSA`, `EC` (P-256/P-384/P-521), `OKP` (Ed25519).
- **Alg/key type coherence:** the validator refuses any combination the IdP didn't advertise — an ES256-header token presented against an RSA JWK is rejected before verification. Blocks classic alg-confusion attacks.

### Shared guarantees (both modes)

- Strict alg allowlist. Accepted algs are the union of what each enabled mode permits; `alg=none` is never accepted.
- Optional `Issuer` claim check.
- `Validate(token)` → `*types.Claims{UserID, Scope, Roles}`. The raw token is parsed, verified, and discarded — never returned.
- `ValidateContext(ctx, token)` plumbs a ctx through to the JWKS fetcher so a hung IdP doesn't stall a request indefinitely.
- `ExtractBearer(header)` — case-insensitive `Bearer` prefix + whitespace-tolerant.

### Construction-time validation

Misconfiguration fails at `NewValidator` rather than on the first inbound request:

- `AllowHS256=true` with a secret shorter than 32 bytes → startup error. Use a randomly generated secret; length validation cannot establish entropy. Existing shorter secrets must be replaced before upgrading.
- Secret supplied but `AllowHS256=false` → error.
- No HS256 AND no JWKS → `Validate` always returns `ErrNoValidator`. The REST server maps this to anon-fallback (when `RequireAuth=false`) or 401 (when `RequireAuth=true`).

---

## Mounting

The REST server's `Start` wires:

```
mux.HandleFunc("/v1/messages", ...)
mux.HandleFunc("/healthz", ...)
mux.HandleFunc("/readyz", ...)
if Telegram != nil  { mux.Handle("/telegram", Telegram) }
if Prompts != nil   { mux.HandleFunc("/v1/prompts/", handlePrompt) }
```

Telegram shares the REST server's listener — one TLS cert, one port, one log stream. A deployment that wants to run them on separate ports can spin up two `Server`s with different RESTConfig values and wire the same agent into both.

### Address binding

`RESTConfig.Addr` defaults to `":8443"`. Tests pass `"127.0.0.1:0"` to let the OS pick an ephemeral port, then read `srv.Addr()` after `Start` binds. `Addr()` is empty before `Start` — both tests and production code rely on this.

---

## Binary wiring (Phase 6h)

`node.Node.wireGateway` constructs the `gateway.Server` when both `FunctionGateway` is enabled for the node AND `cfg.Gateway.Enabled = true`. Either gate keeps the HTTP surface dormant — a gateway node that's in the cluster but waiting to be cut-in can boot without binding a user-facing port.

```
cfg.Gateway.Channels[]   -> switch ch.Type { case "telegram": buildTelegramHandler(ch) ... }
```

The channel list is the extension point. Adding a new backend (Slack, Matrix, Signal) is a new `case` in `wireGateway` plus a handler package; the config shape stays stable. Unknown types log a warn and skip so a typo in one entry doesn't prevent the rest of the server from coming up.

### Secret resolution

Channel-level secrets (`bot_token_ref`, `secret_token_ref`) go through `node.Config.ChannelSecretResolver` if set, else the node's default `APIKeyResolver` (the same `env:`/`file:` scheme LLM providers use). Tests inject canned secrets via `ChannelSecretResolver`; production reads them from env/file.

Empty resolved secrets fail boot loudly — a Telegram channel with no bot token is a silent drop of every webhook, so we surface the misconfig at `node.New` time rather than silently accepting updates that never reach the agent.

### Port + TLS

`cfg.Gateway.HTTPPort` defaults to `8443`. Pass `0` for "OS-picked ephemeral port" (tests rely on this). If any channel in `Channels` supplies `tls_cert` + `tls_key`, that pair fronts the whole REST surface — Telegram's webhook demands TLS, so a deployment that lists Telegram automatically gets HTTPS on `/v1/messages` too. No channel with TLS → plaintext (localhost / reverse-proxy-terminated deployments).

### Gateway without compute

A node with `FunctionGateway` but no `FunctionCompute` has no agent to dispatch to. `wireGateway` returns an error from `node.New` rather than silently serving 503s — operators see the misconfiguration at boot, not at first message.

## Agent auto-resume

When an agent turn returns `NeedsConfirmation`, the channels resume automatically on approval:

- **REST (SSE):** authenticated callers keep the stream open while `handleMessages` long-polls `PromptRegistry.Wait` in a loop. Approved → `agent.ResumeFromConfirmation` with a `Budget.Relax()`'d turn budget, then loop again if the resumed turn hits another confirmation. Denied / TimedOut → short "Confirmation denied/timed_out: <reason>" reply. Anonymous callers instead receive the reason and authentication guidance immediately, without a prompt or wait.
- **REST (JSON):** returns HTTP 409 immediately when confirmation is needed, with the reason and turn ID. Interactive approval requires resubmitting with authentication and SSE; anonymous callers also receive `authentication_required: true`. No prompt is registered and no continuation is stored. Check actions already performed before resubmitting.
- **Telegram:** `handleMessage` sends the inline keyboard and stores the paused turn as the prompt's `Continuation`. `handleCallbackQuery` on Approve reads it back, relaxes the budget, calls `agent.ResumeFromConfirmation`, and `sendMessage`s the final reply. Because the continuation is on the record rather than in a handler's map, the tap can land on a node that never sent the keyboard, and an approval after a restart resumes the turn instead of telling the user to resend.
- **Slack:** Block Kit approvals restore the stored continuation and send the reply or further confirmation back to the originating thread.

A failed cluster heartbeat cancels the lease-bound execution and persistence context
with `turn.ErrLeaseLost` (also exposed as `gateway.ErrLeaseLost`). An independent
lease-loss signal suppresses cache and durable transcript writes even when caller
cancellation came first. Losing ownership during a console approval wait returns
an interruption to both streaming callers, without a final actionable prompt.
The local gate stays held until the handler unwinds and releases;
heartbeats remain independent of hard timeouts during that unwind. Without a cluster
leaser, the execution context is the caller's original context.

Telegram and Slack continuations enter the same conversation gate and cluster
lease as new turns, using the prompt's stored session ID rather than rebuilding
it from a callback's chat or thread. They queue in every mode, including `off`
and `latest`, cannot be superseded, and form a barrier to text folding in
`debounce` and `smart`. An idle continuation starts without a debounce delay.
If a peer holds the cluster lease, admission waits and retries once a second
until it succeeds or the callback context is cancelled. The gate and lease stay
held through the resumed leg's transcript append, including a leg which asks
for another confirmation; an agent error releases them as well. Cancellation
or a lease backend failure prevents execution rather than bypassing the gate.
Transcript writes retain the existing best-effort cache/durable-store behaviour.

Caps are lifted for the remainder of the turn via `TurnBudget.Relax()` — semantically, the user's Approve means "I authorize this turn to continue however it needs to." Counters are preserved so audit records the full trail.

### What the continuation carries

Conversation state: the transcript so far, the user's message, claims, bot ID, canonical principal, system prompt, model, timezone, summary, recall, and the budget already spent. Bot profiles are resolved again on resume so current restrictions still apply.

Two deliberate omissions:

- **Tools.** Node state, rebuilt from the resuming node's own registry. A serialised tool definition would outlive the redeploy that changed it.
- **Budget caps.** Read from the resuming node's current config, so an operator lowering a limit is not overridden by a turn that started before the change. Only the *counters* are restored, and only ever forward — otherwise a confirmation would be a way to reset the allowance.

## Who a message is from

`tgUserIdentity` derives `tg-@<username>` when the sender has one, falling back to the numeric id.
That is fine for a log line and wrong as an identity: Telegram usernames are changeable, and a
freed handle can be claimed by somebody else. Bound to the handle, a rename orphans a person's
history and grants, and the next holder of the handle inherits them.

So the handler resolves at the edge — the only place that still has the numeric id — through
`identity.Resolver.ResolveChannel("telegram", <numeric id>, <derived id>)`. An operator binds the
stable address once:

```toml
[[user]]
id = "alice"
channels = [{ type = "telegram", address = "123456789" }]
```

and `claims.UserID` becomes `alice` regardless of what handle they are using.

Unbound senders fall back to the derived id, so a deployment that declares no bindings behaves
exactly as before and a new person can talk to the bot without a config edit first. A lookup
failure logs and falls back too — an outage must not reassign somebody's identity or lock them out
of their own history.

### Binding somebody who already has history

Binding re-points that person at a new canonical id. Everything they own was written under the old
one, so it stays there — not deleted, not theirs any more, and invisible to them.

Two ways to handle it:

**Carry it over.** Stop the node and rebind:

```
lobslaw identity rebind tg-@alice alice          # dry run, shows what would move
lobslaw identity rebind tg-@alice alice --apply
```

It rewrites owners on vector and episodic records, commitments, scheduled tasks, prompts, session
`user_id`s, and policy rules whose subject is that person — including the ones an "always" approval
minted. It does **not** touch `role:` or `scope:` subjects, which name a group rather than a
person, and it will not merge two `user_prefs` records: prefs are keyed by the id itself, so it
reports the conflict and leaves both in place for you to reconcile by hand.

**Or start clean.** Bind the person and let them re-approve what comes up. Nothing is lost that
matters if the deployment is young — memory they cared about can be re-stated, and grants re-given
the next time each one is asked for. This is the simpler path and it is a legitimate choice.

## Responsiveness

A turn takes seconds. What the user sees during those seconds used to
be a Telegram-only concern, written against `*TelegramHandler`; REST
got none of it and every future channel would have reimplemented it or,
more likely, not.

The timers now run against a `Responder` (`internal/gateway/responder.go`):

```go
type Responder interface {
    Typing(ctx context.Context) error
    Interim(ctx context.Context, text string) error
    Final(ctx context.Context, text string) error
}
```

| Timer | Default | What it does |
|---|---|---|
| `TypingInterval` | 4s | Re-signals presence. Under Telegram's ~5s clear window so the indicator reads as continuous. Fires immediately, not after one interval — that first interval is exactly when a user decides nothing is happening. |
| `InterimTimeout` | 30s | One progress message. Single-shot; repeating it doesn't make the turn faster and reads as a stuck loop. |
| `HardTimeout` | 90s | Caps the turn. Applies to every channel, including ones with nobody watching. |

Zero on any field takes the default; **negative disables** that timer,
which is how a channel with no live viewer opts out of typing without
opting out of the hard timeout.

Interim messages are gated on the SOUL's `EmotiveStyle.Directness`
(≥7 skips them): a terse personality emitting "still working on this…"
reads as a different assistant than the one the operator configured.
No SOUL wired means they are emitted — the absence of a personality is
not a terse one.

The timers are tested once, against a fake `Responder`. Adding a
channel should not mean adding timer tests.

### Per channel

| Channel | Typing | Interim | Final |
|---|---|---|---|
| Telegram | `sendChatAction` | `sendMessage` | `sendMessage` |
| REST (SSE) | `event: typing` | `event: interim` | `event: final` |
| REST (JSON) | no-op | no-op | handler writes the body |

A REST client opts into streaming with `Accept: text/event-stream`.
Both the header **and** a flushable `ResponseWriter` are required —
buffering an SSE stream delivers every "progress" event at once, after
the turn it was narrating has finished. A client that does not ask gets
JSON; a turn needing confirmation returns HTTP 409 immediately.

The **hard timeout applies either way**, and that is the part that
matters most: REST had no cap at all, so a stalled provider hung the
request until the client gave up.

### Why the hard timeout used to not work

Worth recording, because the failure was in the code meant to handle it
gracefully. On timeout the agent produces a "this took too long" reply
rather than a bare error, and that call needs a *fresh* context — the
expired one would cancel it before it started.

It used `context.Background()`. So a provider that had stopped
responding — the usual reason a turn hits its cap — was re-entered with
a context that could never cancel, and the request hung anyway.

The summary call is now bounded by `AgentConfig.SummaryTimeout`
(default 15s), built with `context.WithoutCancel` so it survives the
expiry without inheriting immortality. Worth lowering alongside a short
`HardTimeout`: a 15s tail on a 30s cap is most of the budget again.

### What is deliberately not shared

Confirmation rendering. R10 proposed a `Prompt` method on `Responder`,
and the two channels differ genuinely: Telegram sends an inline
keyboard and waits for a callback, authenticated REST emits a prompt id over SSE and
long-polls; JSON requires an authenticated SSE retry. An interface over two things that differ that
much, for a third channel that does not exist, would be a guess rather
than a generalisation — it can be added when a channel arrives that
makes the right shape obvious.

## Conversation history

Both channels get prior context from `conversationLog` (`internal/gateway/conversation.go`), a two-tier store:

```
channel turn
     │
     ├── Load  ──► durable SessionStore (raft) ──► falls back to cache on error or empty
     │                                                        │
     └── Append ──► in-memory cache (always) ─────────────────┘
                └── durable SessionStore (best-effort; leader-only)
```

The durable tier is `memory.SessionService`, adapted at the wiring layer by `internal/node/wire_sessions.go` — the gateway holds only its own `SessionStore` interface, the same decoupling used for `ChannelStateStore`.

Append never fails a turn. Losing history is bad; failing a turn the agent already completed — after tools ran and the user got their reply — is worse. A write rejected because this node isn't the raft leader is translated to `gateway.ErrSessionUnavailable` and logged at debug, since it's expected rather than broken.

With no session store wired (a gateway-only node, or a test), the whole thing degrades to the pre-session in-memory behaviour.

### Per-channel conversation identity

| Channel | Session id | Default |
|---|---|---|
| Telegram | `telegram:<chat_id>` | always on — one thread per chat |
| REST | `rest:<session_id>` | **off** unless the request carries `session_id` |

REST is opt-in because it has no natural conversation boundary. A script firing independent one-shot requests under a single token must not accumulate them into one ever-growing thread, so omitting `session_id` keeps the original stateless behaviour:

```json
POST /v1/messages
{"message": "what did I just ask you?", "session_id": "cli-42"}
```

REST persists after the confirmation loop resolves, so an approved-and-resumed turn is recorded once and complete rather than twice in halves.

See [MEMORY.md → Sessions](MEMORY.md#sessions) for the storage layout, the trimming rules, and the leader-only caveat.

## What's not yet shipped

Callouts deferred past Phase 6h:

- **`GET /v1/health`.** Owned by Phase 11 (audit). `/v1/plan` is mounted and gated like every other user-data route.
- **ACME / Let's Encrypt.** TLS certs are passed explicitly; automatic issuance isn't wired.
- **REST cross-node resume.** REST holds the connection open and resumes in the request that raised the prompt, so it stores no continuation. A REST turn approved elsewhere still records the decision, but the original request has to be re-sent.

See [PLAN.md Phase 6](../archive/PLAN.md#phase-6-channels-rest--telegram--shipped) for the shipped-scope summary.

---

## Conversation-scoped approvals are replicated

"Approve for the rest of this conversation" used to be honoured out of
a `map[string]struct{}` in one process. The argument for that was real
— a grant outliving what the user was looking at is one they did not
knowingly give — but it only ever covered the **restart** axis.

On the **cluster** axis it never held. Same conversation, same
continuity the user was reasoning about, and they were asked again
because the next message landed on a different node. That is not the
continuity ending; that is routing.

Grants now live in `BucketSessionGrants`, keyed
`<session_id>\x00<action>\x00<resource>` — NUL-separated so a channel
id containing the separator cannot forge a key belonging to another
conversation, and prefixed by the same `<channel>:<channel_id>` key
`SessionRecord` uses so a conversation's grants can be dropped
alongside its transcript.

### The bound is explicit now

The process exiting used to be the TTL. That made the lifetime of a
security grant a function of deploy cadence — weeks on a stable
cluster, ninety seconds during a rollout — and neither of those is a
decision anybody made.

```toml
[security]
session_grant_ttl = "24h"   # default
```

A day, because the unit the user was reasoning about is a conversation
and conversations are a day-shaped thing.

**Expiry is enforced on read**, not by the sweeper. A grant revoked
only when a background pass gets round to it is live for however long
that pass is behind, and "how stale is the sweeper" must not be a
question a permission check has an answer to. The hourly leader-gated
sweep is bucket hygiene — it stops one dead record accumulating per
confirmation ever answered.

**A grant with no expiry is treated as expired, not as eternal.** Every
path that creates one writes the field, so a record without it is one
this code did not write, and the safe reading of "I do not know when
this stops" is that it already has.

### What a node with no raft gets

`SessionApprovals` uses the in-process map only when no durable store is
wired. Wiring a durable store discards existing local grants. With a durable
store, every check reads it, so revocation and expiry take effect on the granting
node as well as other readers. Durable grants leave no local copy.

A failed Raft apply reports that no grant was recorded and leaves no local
fallback. The standing approval must be recorded durably before later calls can
use it. Nodes without a durable store retain process-local approvals.

### Forgetting a conversation

`SessionGrantStore.RevokeSession` drops every grant belonging to one
conversation, expired ones included. A cleared conversation must not
keep privileges the user believes they revoked — and "forget" should
be a statement about what is *stored*, not about what is currently
enforceable.

---

## Review notices

`propose` mode fills a queue nobody is told about. The CLI can show it,
but only to somebody who already suspects it exists — and a queue you
have to remember to check is one you check once. Meanwhile the curator
expires unreviewed proposals, which turns *"nobody was told"* into *"a
decision was made by timeout"*.

So the notice **rides out on a turn the user is already having**:

```
…the answer to whatever they asked…

———
2 skills waiting for approval, 1 refinement waiting for review — `lobslaw learned pending --all`
```

That is the whole design. No push mechanism, no per-channel addressing,
no delivery guarantees to get wrong. **Any channel that can send a
reply can carry it**, which is what makes adding a channel later
configuration rather than code — there is a test that a channel the
code has never heard of works the moment it is named.

### Opting in

```toml
[self_learning.notify]
channels = ["telegram"]
subjects = ["user:tg-@john"]
interval = "24h"      # default
```

**Both allowlists must match.** Not a boolean, and not either-or:

- `channels` decides **where**. Adding Slack later is a string.
- `subjects` decides **who**, and that cannot be inferred — the person a
  notice concerns is the one who can act on it, and nothing in the
  conversation says who that is.

A channel allowlist on its own would tell a group chat what the
operator has pending. Empty means none, in both directions: silence is
the safe default for a feature that reports a review queue.

The source is owner-scoped too, so being permitted to receive notices
does not make somebody able to learn what a *different* principal has
pending.

### Three details

**Appended to the outbound text only — never to the transcript.** A
notice recorded as an assistant message is one the model reads next
turn and reasons about, at which point the agent is discussing its own
pending proposals with the user. And it is in the summary forever.

**One per conversation per interval, default 24h.** A nudge appended to
every turn stops being information within an hour, after which it is
read past — worse than never having sent it. The interval is marked on
the **send**, not on the attempt: marking on the attempt would let an
empty queue today silence a full one tomorrow.

**It never fails a reply.** A notice is a courtesy riding on somebody
else's turn; failing a reply the user is waiting for because the
courtesy could not be assembled is the wrong trade in every case.

The rate-limit state is per-process, deliberately — unlike session
grants. The consequence of getting it wrong is one extra line on one
reply, which does not earn a raft round trip on the reply path.

---

## Operator credentials

An operator administering the cluster from a laptop needs a credential
that is **not** a node's.

```console
$ lobslaw cluster export-operator alice \
    --config /etc/lobslaw/config.toml \
    --out ~/.config/lobslaw/prod
Signed an OPERATOR certificate for "alice":
  cert: ~/.config/lobslaw/prod/operator.pem
  key : ~/.config/lobslaw/prod/operator-key.pem
  ca  : ~/.config/lobslaw/prod/ca.pem
```

### Why not a node certificate

A node certificate carries `ServerAuth` as well as `ClientAuth`,
because a node both dials its peers and serves them. Handing one to a
laptop hands over the ability to present as a cluster member — and
revoking that person then means rotating a node's identity, while every
action they took is attributed to a host rather than to them.

### Administers but cannot join

Two halves, and only both make it true:

- **Client authentication only.** Nothing can serve with it, so it
  cannot answer connections as a node.
- **`OU=operator`, refused on peer-only services.** ClientAuth alone
  would not stop it — a peer dials as a client too — so the server
  refuses that OU on `/RaftTransport/`, `AgentService` and `ConsoleService`, on both the unary and the
  streaming interceptor. Raft's transport is streaming; a unary-only
  guard would cover nothing that matters.

Enforced at the **server**. A check on the client is a check the
attacker controls.

An unidentified caller is refused on the peer-only path rather than
admitted. mTLS is mandatory on that listener, so a call with no
verified chain is not a configuration this cluster has — and guessing
in favour of the caller is the wrong way to be wrong about consensus.

Operator certificates are shorter-lived than a node's by default: a
person's credential lives on a laptop that travels.


REST media uses `upload_ids` on `/v1/messages`; both upload and redemption
require a valid JWT even when anonymous text chat is enabled. Uploads remain
local to one gateway process in `incoming_dir`: provision 256 MiB plus headroom
for other channels and abandoned directories. The process caps 128 files;
each owner caps 64 MiB / 32 files, including full-size in-flight reservations.
See [REST media configuration](../user/configuration/channels.md) for formats,
expiry, routing affinity and examples.

### Inbound webhook confirmations

Local webhook execution uses the durable task lifecycle when exactly one
configured operator can own approvals. POST returns 202 with an approval ID;
the same secret authenticates GET outcome polling, which resumes ready work.
See [webhook task approvals](TASK_APPROVALS.md#webhook-invocations) for authority,
budget and checkpoint handling. Other confirmations return an explicit 409.

### Owner decision surfaces

Web chat confirmations are listed separately from durable task approvals through
`GET /v1/prompts/` and the typed `QueryConsole.prompts` peer query. Both Home and
Requests read this owner-filtered list on mount and poll it; browser chat state
is not evidence that nothing is waiting. One-time answers use the existing prompt
resolution endpoint. Telegram's bound-recipient dispatcher reads these same
prompts even when ordinary task notifications are disabled, retains delivery
receipts, retries failed sends and removes buttons when a decision closes. An unsent task
review remains closed; its delivery warning is retained separately from its
decision state. Journal recovery closes an interrupted turn’s own waiting prompt
before offering a new conversation, without executing its saved work.

Bot chat does not automatically attach unrelated inbox work. Explicit
job context, attached reports, exposed recalled memory and tool output retain
their existing trust restrictions. A selected job still receives the existing progress context.
