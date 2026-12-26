# Channels

A **channel** is a way for users to talk to lobslaw. Telegram is the most-tested; Slack, REST and webhooks ship; Discord and Matrix don't yet.

> [!WARNING]
> **The allowlist is the gate, not `[[user]]`**
>
> Every channel authorises inbound messages from its **own** `user_scopes` map. `[[user]]` binds identity, timezone and roles — it grants **no** access. A channel with an empty `user_scopes` and an empty `gateway.unknown_user_scope` silently drops every message, with no reply and only a log line. That looks identical to a broken connection.

## Telegram

```toml
[[gateway.channels]]
type          = "telegram"
bot_token_ref = "env:TELEGRAM_BOT_TOKEN"
mode          = "poll"
user_scopes   = { "123456789" = "owner", "987654321" = "household" }
```

`mode = "poll"` uses Telegram's long-poll `getUpdates` and needs no inbound network — the right default behind NAT. The alternative, `mode = "webhook"`, additionally requires `secret_token_ref`; leaving both unset fails at boot.

Egress role: `gateway/telegram` → `api.telegram.org` only.

Group chats are treated as **shared conversations**, which narrows what passive recall may surface into them — see [Slack → shared conversations](#shared-conversations) for the rule, which applies to both channels.

With `command:exec` permission for `tasks`, use `/tasks` in a private chat to review your waiting tasks with expiring **Approve** (one invocation) and **Deny** buttons; task notices include this command.
Budget pauses offer only **Deny** in Telegram; extend their budget in the console or through the REST API.

### Editing a message

Edit text or a media caption within 15 minutes of sending it and lobslaw sends a
new answer, as a reply to that message. Its conversation history keeps the edited
exchange in place of the original exchange. If an answer is still running, it
finishes first; the edit then runs separately in every queue mode. An edit does
not undo actions already performed, such as sending an email.

Edits of messages combined by debounce or smart queues are refused; send the
correction as a new message. Edits whose original turn is no longer available are
also refused. Older edits are ignored. Set the window in your configuration:

```toml
[gateway]
telegram_edit_window = "15m"
```

Zero or an omitted value uses the default. The age is measured from when you
first sent the message. Editing a caption is a text correction; the media is not
inspected again automatically. For durable edit history, use polling or route
webhooks to the memory leader; a webhook handled on a follower retains the edit
only in that process's fallback history if persistence is refused.

## Slack

```toml
[[gateway.channels]]
type          = "slack"
bot_token_ref = "env:SLACK_BOT_TOKEN"   # xoxb-…
app_token_ref = "env:SLACK_APP_TOKEN"   # xapp-…, needs connections:write

allowed_channels = ["dm", "C0123ABC"]         # "dm" = every DM; ["*"] = anywhere it is invited
user_scopes      = { "U06DZJWNACV" = "owner" }
```

Two tokens with different jobs: the **bot** token signs every Web API call, the **app** token opens the Socket Mode connection. Neither substitutes for the other, and both are required at boot.

Socket Mode is an **outbound** WebSocket, so this channel needs no public ingress, no Request URL and no request-signature verification. Egress role: `gateway/slack` → `slack.com` and `*.slack.com` (the wildcard is unavoidable — `apps.connections.open` picks a per-connection WSS subdomain).

The loop is pinned to the raft leader. Slack delivers each event to exactly one open connection, so two connected nodes would split a conversation between them at random.

### Slack app setup

In api.slack.com/apps:

1. **Socket Mode** → enable.
2. **Event Subscriptions** → enable, then *Subscribe to bot events*: `app_mention`, `message.im`, `message.channels`, `message.groups`, `message.mpim`.
3. **App Home** → enable the Messages Tab and tick *"Allow users to send Slash commands and messages from the messages tab"*. Without this the DM box is greyed out and `message.im` never fires.
4. **Slash Commands** → create `/lobslaw` (leave the Request URL blank). One umbrella command covers every command; see [Commands](#commands).
5. **Interactivity & Shortcuts** → enable (leave the Request URL blank — Socket Mode carries the payloads). Without this Slack never sends `block_actions`, so the buttons on a confirmation render but tapping them does nothing at all: no approval is recorded and the paused turn waits until it times out into a deny.
6. Invite the bot to any channel you want it in: `/invite @yourbot`.

Bot scopes needed: `app_mentions:read`, `chat:write`, `commands`, `users:read`, plus `channels:history`/`groups:history`/`im:history`/`mpim:history` for the conversations you want readable.

Granting `chat:write.public` is **not** recommended: without it the bot cannot post to a channel it was never invited to, which is a useful floor under the allowlist.

### `allowed_channels`

Empty is **closed**. An operator who has not said where the bot may act has not thereby said "anywhere".

It is enforced in two places, and both matter:

- on inbound events, deciding which conversations produce turns;
- inside `slack_read_channel` / `slack_search`, deciding which conversations the agent may fetch.

Enforcing only the first would govern what the agent *hears* while leaving what it can *go and read* wide open.

Three forms of entry:

| Entry | Matches |
|---|---|
| `"C0123ABC"` | that conversation, by id |
| `"dm"` | every direct message |
| `"*"` | every conversation |

`"dm"` exists because a DM's id is minted per user on first contact, so there is nothing to write down in advance. Without it, the only configuration that let anyone DM the bot was `["*"]` — which also opened every channel it had been invited to. The shape most deployments want is:

```toml
allowed_channels = ["dm", "C0123ABC"]   # anyone may DM it; it speaks in one channel
```

### Slash commands

A message matching `/<name>` is dispatched as a command **only when that command is registered**. Anything else — `/start`, which every Telegram client sends automatically on first contact, or `/help me pick a model` — falls through to the agent as an ordinary message.

That fall-through is deliberate. Answering every unregistered `/word` with *"Unknown command"* means the first thing a new Telegram user hears from the bot is a complaint about something they never typed.

### Threads and DMs

A thread is its own conversation, keyed `<channel>/<thread_ts>`, so each thread carries its own transcript and memory rather than interleaving into the channel's. Replies go into a thread in channels and inline in DMs.

### Shared conversations

Anything that is not a 1:1 DM — a Slack channel, group DM, or Telegram group — is a **shared conversation**, and passive recall is narrowed there: the agent surfaces only memories the **speaker** owns, plus memories that **this conversation** produced.

Without that rule the speaker changes between turns and recall keyed on them alone would surface whatever the last person to type happens to own, to an audience that never owned any of it. DMs are unaffected.

An unknown channel type counts as shared. The two ways to be wrong are not symmetric: under-sharing costs some recall, over-sharing discloses one person's memories to a room.

The rule is **not** limited to passive recall. `memory_search` and the other `memory_*` builtins go through the same audience filter, so an explicit search in a shared conversation returns records other people own if this conversation produced them. That is the consistent choice — a rule that applied to background recall but not to the tool the model can simply call would not be a rule — but it is worth knowing before you ask the bot to search in a busy channel.

### Reading Slack as a source

`slack_read_channel` and `slack_search` let the agent read history. They are the only builtins with **no default-allow policy seed** — reading a workspace's conversations is an operator decision, so it takes an explicit rule:

There is **no per-user membership check**. `allowed_channels` is operator-global, so anyone who gets past the tool policy can read any allowed channel from a DM, whether or not they are a member of it. That is a much coarser rule than the shared-conversation rule above, and it is the doorway to the same content that rule is careful about — so scope the policy by subject, and list conversations rather than reaching for `"*"`.

```toml
[[policy.rules]]
id       = "owner-slack-read"
subject  = "scope:owner"
action   = "tool:exec"
resource = "slack_*"
effect   = "allow"
priority = 20
```

`slack_search` is a bounded local scan over recent history, not a workspace search: Slack's `search.messages` needs `search:read`, a user-token scope a bot cannot hold. Treat a miss as "not in recent history", never as "never said".

## Signal

Signal is linked with [`lobslaw signal link`](../operating/cli.md) and configured as a `type = "signal"` entry in `[[gateway.channels]]`; the [reference](./reference.md) lists its keys and what it needs to start. It answers direct messages only, from the ACIs in its `user_scopes`.

### Answering a confirmation

Signal has no buttons, so a confirmation arrives with its answers numbered. Reply with one of the numbers, or `yes` for approve once and `no` for deny where the message offers them. A reply that looks like an answer but isn't one of those, such as `6` or `1.`, is asked again and approves nothing. A request too long to show in full can only be denied over Signal. If it should run, send the request again from a channel that can show it in full and approve it there: approving the Signal confirmation anywhere else does not carry on the paused turn.

Only the latest confirmation can be answered. It is cancelled, approving nothing, by:

- any other message, which then runs as usual;
- `/new` or `/grants revoke`;
- a newer confirmation;
- the timeout, `[gateway] confirmation_timeout` (15 minutes by default).

After a restart, or once the channel has moved to another node, the answer has to quote the confirmation: reply to it, or to the message asking again, with Signal's reply (swipe the message). An answer that quotes nothing is asked again, and one that quotes a different message answers nothing.

## Email

Email is a `type = "email"` entry in `[[gateway.channels]]`; the [reference](./reference.md) lists its keys. It polls a mailbox you provide over IMAP and replies over SMTP, in the same thread, from `address`. Use an app password for `password_ref`: Gmail and Microsoft 365, which need OAuth, are not supported yet.

Only the addresses in `user_scopes` are answered, and only when the receiving server named in `trusted_authserv_ids` vouches for that exact address. It does so when it records the sender logged in to it as that address, or when the sender's domain is in `trusted_sender_domains` and passes DMARC, or SPF or DKIM aligned with it; on a domain pass the bot's address must also be in To or Cc and the Date no more than three days old, so a signed message sent to someone else cannot be replayed (a Bcc, alias or plus-address delivery to the bot needs the login evidence). A domain pass alone only shows the mail came from the domain, so list a domain only if its mail service lets each account send solely as its own address. The receiving server must also remove incoming Authentication-Results headers that claim its name. Everything else stays unread with a line in the log. A reply to the bot's answer continues the same conversation; a new email starts a new one. Quoted earlier messages are dropped, and the rest of the email, forwarded text included, counts as untrusted content, so a turn it starts cannot act outside what untrusted content allows without asking.

Each reply, cut to 48 KiB, is kept in the cluster, encrypted and marked as being sent, before every attempt; a node only changes a kept reply if no other node has changed it since it was read, so one with an out-of-date view of the cluster cannot send it again. The outbox uses the cluster's encrypted store, so it needs the memory key; without one, replies waiting for a retry are kept only in the polling node's memory and are lost if it stops. Replies left in the outbox by an earlier release are moved across after upgrading, and each is sent only once its old copy is gone; a node without the memory key leaves them where they are until one is configured. Rolling back after that is not safe for replies still waiting: the earlier release cannot see replies already moved, so let the outbox drain first. One the SMTP server certainly did not take is sent again on later polls under the same Message-ID; one it refused, or whose fate is unknown, including one whose attempt a stopped node left unfinished, is not sent again, so a reply is never delivered twice but can occasionally be lost. Up to 50 unread messages are looked at per poll, and half of those places are kept for mail not looked at yet, so messages waiting to be retried cannot hold up new ones. A message is recorded before anything acts on it, so if the polling node stops part-way, the next one picks the message up rather than skipping it.

Not yet: attachments are noted but not read, a turn that needs confirmation stops and says so, and the channel sends no notifications.

## Commands

Slash commands share one dispatcher across channels, so `/new` means the same thing everywhere. Built in: `help`, `whoami`, `status`, `new`.

Every command is evaluated by the policy engine under action `command:exec` with the command name as the resource, and is **default-deny** — the builtin default-allow seed covers tool paths only:

```toml
[[policy.rules]]
id       = "operator-commands"
subject  = "role:operator"
action   = "command:exec"
resource = "*"
effect   = "allow"
priority = 20
```

On Slack these arrive as `/lobslaw <command>`; a directly-registered `/status` also dispatches as itself. Replies are ephemeral — only the person who ran it sees the output. `whoami` refuses to run outside a DM, since it prints your principal, scope and roles.

**File attachments** are downloaded to `/workspace/incoming/<turn_id>/` and surfaced to the agent's prompt as `[user attached: <local-path>]`. The agent can then call vision / audio / pdf builtins on the local path.

## REST

```toml
[[gateway.channels]]
type = "rest"

[auth]
require_auth = true
issuer       = "https://accounts.google.com"
jwks_url     = "https://www.googleapis.com/oauth2/v3/certs"
```

REST is served on the gateway HTTP port (`[gateway].http_port`, 8443 by default); the channel has no listener of its own. Token validation is configured once, in `[auth]` (see [JWT validation](#jwt-validation)), not per channel.

Speaks the standard agent shape:

```http
POST /v1/messages
Authorization: Bearer <jwt>
Content-Type: application/json

{
  "message": "what's on my calendar tomorrow?",
  "session_id": "daily-chat"
}
```

```http
HTTP/1.1 200 OK

{ "reply": "...", "tool_calls": [...] }
```

Streaming uses `Accept: text/event-stream` and returns server-sent events (SSE).

Interactive confirmation requires authentication and SSE. If an authenticated
JSON turn reaches a confirmation gate, it returns immediately with HTTP 409:

```json
{
  "error": "confirmation needed; interactive approval requires streaming (SSE); retry with Accept: text/event-stream",
  "status": "needs_confirmation",
  "streaming_required": true,
  "confirmation_reason": "<reason for confirmation>",
  "turn_id": "<original turn id>"
}
```

No prompt is registered and the session is released. Anonymous callers also receive `authentication_required: true` and the error `confirmation needed; approval requires an authenticated caller; retry with a bearer token and Accept: text/event-stream`. They must authenticate to approve; changing only `Accept` cannot complete approval. Anonymous SSE turns end immediately with the confirmation reason and authentication guidance, without registering a prompt.

To approve, resubmit with `Authorization: Bearer <jwt>` and `Accept: text/event-stream` (or keep an existing authenticated login cookie): the stream emits a `needs_confirmation` event with a `prompt_id`, which you resolve as the same authenticated user with `POST /v1/prompts/<id>/resolve` and `{"approve": true}` while the stream stays open. Actions earlier in the JSON turn may already have run, so check them before resubmitting.

REST has **no async push** — replies are request/response. Use Telegram (or wire a webhook) for push notifications.

### Images and recorded speech over REST

Upload the raw image or audio body first, then include the returned `upload_id`
in a message. The upload endpoint streams to disk; file bytes do not go into the
message JSON or its existing 1 MiB request limit.

```sh
curl --fail-with-body "$GATEWAY/v1/uploads" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: image/png' \
  --data-binary @photo.png
# {"upload_id":"upload-...","mime_type":"image/png","size":12345,"expires_at":"..."}

curl --fail-with-body "$GATEWAY/v1/messages" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  --data '{"message":"What is in this picture?","upload_ids":["upload-..."],"session_id":"daily-chat"}'
```

A browser can send a `File` or recorded audio `Blob` directly as the fetch body;
use its supported MIME type in `Content-Type`. Do not wrap it in `FormData` or
base64. For audio, use a prompt such as "Transcribe this recording". A message
may omit `message` when it supplies uploads. Vision and speech recognition use
the existing `read_image` / `read_audio` tools and their configured providers;
uploading a file does not itself enable those capabilities.

Supported media types: `image/png`, `image/jpeg`, `image/gif`, `image/webp`,
`audio/ogg`, `audio/webm`, `audio/mpeg`, `audio/mp4`, `audio/wav`, `audio/x-wav`,
and `audio/flac`. MIME parameters such as `audio/webm;codecs=opus` are accepted.
The media tool validates the actual file; declaring a MIME type does not convert
or validate the recording's codec.

- Maximum file size: **32 MiB**, checked while reading, including chunked uploads.
- Maximum staging capacity: **256 MiB and 128 files per gateway process**.
  Each owner is limited to **64 MiB and 32 files**.
  In-progress uploads reserve 32 MiB each; capacity exhaustion returns HTTP 429.
- Up to **16 upload IDs per message**. Unknown, expired, duplicate or another
  user's IDs return HTTP 404. Oversized uploads return 413; unsupported types 415.
- Uploads expire after **one hour**. Files in use by a queued or active turn are
  retained until that request finishes, including its confirmation wait.
- Uploading and redeeming IDs require a valid JWT with a nonempty user ID,
  including when `require_auth = false` permits anonymous text chat.
- Files live in a private temporary subdirectory of `[gateway].incoming_dir`.
  Provision at least the process staging budget plus headroom for other channels
  and abandoned directories; quotas apply separately to each gateway process.
  They are removed on expiry or graceful shutdown. After an abrupt process kill,
  an operator may remove abandoned `rest-uploads-*` directories once the owning
  process has stopped. Never remove directories used by a running gateway.

Upload and message requests must reach the **same gateway process** (use session
stickiness with multiple replicas). IDs do not survive restart and are not
replicated or backed up. Re-upload expired files for later conversation turns.
Media turns remain separate under `debounce` and `smart` queue modes; `latest`
and `off` still return an explicit rejection when they discard a request.

### JWT validation

There is one validator per node, configured in `[auth]`. Either fetch signing keys from a JWKS endpoint:

```toml
[auth]
require_auth = true
issuer       = "https://<team>.cloudflareaccess.com"
jwks_url     = "https://<team>.cloudflareaccess.com/cdn-cgi/access/certs"
```

or verify HS256 tokens signed with a shared secret of at least 32 bytes:

```toml
[auth]
require_auth   = true
issuer         = "lobslaw-home"
allow_hs256    = true
jwt_secret_ref = "env:LOBSLAW_JWT_SECRET"
```

The validator verifies the signature and expiry. When `issuer` is set, a token's `iss` must equal it, and a token with no `iss` is rejected. The audience (`aud`) is not checked, so with a shared identity provider such as Cloudflare Access, any application's token from that issuer is accepted. The token's `sub` names the user: it must equal a `[[user.channels]]` `type = "rest"` address (see [User scopes](#user-scopes)).

`require_auth = true` rejects requests without a valid token. With it false, a valid token is still honoured. Anonymous requests require a non-empty effective REST scope (`anonymous_rest_scope`, falling back to `unknown_user_scope`) and a loopback peer unless `allow_remote_anonymous = true`. Empty or blank scope requires authentication even on loopback and cannot be overridden by `allow_remote_anonymous`. The user id `anon` cannot be a bearer identity: its tokens are refused when auth is required and treated as anonymous otherwise.

Reading or answering a prompt over REST needs an authenticated caller who owns it. Anonymous callers receive 404 for every prompt, and anonymous turns needing approval end without registering one. Retained prompts with empty owners or `anon` owners are visible to nobody, including after a restart or upgrade.

Unknown keys are ignored rather than rejected, so a misspelt or per-channel `require_auth` leaves the endpoint open without any warning.

## Webhooks (inbound)

```toml
[[gateway.channels]]
type              = "webhook"
name              = "ci"
webhook_path      = "/hooks/ci"            # default: /webhook/<name>
shared_secret_ref = "env:WEBHOOK_SHARED_SECRET"
scope             = "webhook"                  # default
ingest            = false                      # default true: keep these turns out of episodic memory
```

Webhooks are served on the gateway HTTP port. External services POST to `http://<host>:8443/hooks/ci` with `Authorization: Bearer <shared secret>`, either JSON (`{"prompt": "..."}`) or a `text/plain` body used as the prompt. Each POST becomes one agent turn in `scope`, and the reply is returned in the response body. The secret is compared as a bearer token; the request body is not HMAC-signed, so a sender that only signs payloads (GitHub's `X-Hub-Signature-256`, Stripe's `Stripe-Signature`) needs a relay that adds the header. Useful for anything that can set a header: CI jobs, Home Assistant automations, scripts, IoT triggers.

With local compute and exactly one configured `[[user]]` holding the `operator`
role, webhook invocations use durable task approvals. A paused POST returns
HTTP 202 with `status = "needs_confirmation"`, `confirmation_reason`, and
`approval_id`. The operator approves in the console task approvals view or
through `/tasks` in Telegram. The caller polls
`GET <webhook_path>?approval_id=<id>` with the same bearer secret; polling claims
approved work once, resumes it and returns HTTP 200 with the completed `reply`.
Keep polling after another 202. Denied, expired, cancelled or uncertain work
returns 409; do not repeat its POST automatically. Budget pauses expose
`requires_budget_extension = true` and require an explicit bounded extension.
Approval never changes the webhook's scope or creates reusable grants.
Without local compute or a unique operator, a confirmation returns HTTP 409
with `status = "confirmation_unavailable"` and an explanation that it cannot
resume, including when the budget is exhausted.

## User scopes

`[gateway] anonymous_rest_scope` overrides `unknown_user_scope` for anonymous REST
callers only, when non-empty. A signed-in caller whose token or session carries no
scope still gets `unknown_user_scope`, so opening anonymous REST never changes what
signed-in callers can do. When omitted or empty, REST uses `unknown_user_scope` for backwards
compatibility. Whitespace-only overrides select strict mode. Telegram and Slack
always use `unknown_user_scope`, so a REST-only `public` scope does not admit
unmapped messaging users. `require_auth = true` still requires authentication.

Upgrading: an existing config that leaves `unknown_user_scope` empty and relied on
anonymous loopback REST now gets 401. Sign in, or set
`anonymous_rest_scope = "public"` to keep the old local behaviour.

Empty or blank `gateway.unknown_user_scope` enables strict mode for messaging channels
and for REST when `anonymous_rest_scope` is not set. The values
`denied`, `deny`, `none` and `reject` are reserved rejection words (case-insensitive, with surrounding whitespace ignored). They reject
unmapped Telegram and Slack users and require authentication for REST requests using that fallback, even when
`require_auth = false`. Startup logs state that unknown users are rejected.
Other scope names grant access subject to policy, including wildcard rules; a
scope name alone does not restrict tools. Empty or whitespace-only channel mappings
reject the sender without falling through to the default scope.

Without explicit scope binding, users fall through to `gateway.unknown_user_scope` (recommended: `public`, or empty to reject). Scopes:

- `owner` — you, the operator. Sensitive built-ins are typically allowed for this scope.
- `household` — trusted family members. Allow read tools + maybe scheduling.
- `public` — strangers. Allow `current_time` and not much else.

**Scope comes from the channel's `user_scopes` map, and only from there.** `[[user]]` does something different and complementary: it binds a channel address to a canonical principal, and declares the policy roles that person holds. Both are usually needed.

```toml
# Authorisation: may this person talk to the bot, and as what?
[[gateway.channels]]
type        = "telegram"
user_scopes = { "123456789" = "owner" }

# Identity: who is this person, across channels?
[[user]]
id           = "alice"
display_name = "Alice"
timezone     = "Europe/London"
roles        = ["operator"]

[[user.channels]]
type    = "telegram"
address = "123456789"

[[user.channels]]
type    = "rest"
address = "alice@idp"   # JWT sub; matching display names are not a link

# Roles only reach a channel with no JWT via an alias. The key is the
# channel-DERIVED id ("tg-<id>", "slack-<team>-<user>"), not the bare
# address above.
[identity.aliases]
"tg-123456789" = "alice"
```

REST web login (`POST /v1/session`) uses that `type = "rest"` address. The operator must declare the `[[user]]` first — there is no self-signup, and logging in does not grant `role:operator`.

The browser also accepts a one-time code minted by `lobslaw login --config <path>` with an enrolled JWT in `LOBSLAW_LOGIN_TOKEN` (or `--token`). Assistants cannot mint codes, including in direct operator conversations: credentials must not enter model context. The code expires after five minutes, works once, and repeated wrong codes are logged as a warning on the node. Loopback is not an authentication bypass, including when a local reverse proxy forwards remote requests. In split web/compute deployments, obtain the code from the web node; login codes and cookies are node-local.

There is no `scope` key on `[[user]]`; a scope written there is silently ignored. `lobslaw doctor` checks the alias and role wiring and names what is missing.

User prefs live in raft; once bound, they persist across restarts.

## Notification routing

When the agent (or a commitment, or a research task) calls `notify(text="...")`:

- **Inbound originator known** → reply on the same channel (Telegram chat_id).
- **Self-generated (commitment, research, scheduled task)** → broadcast to every channel bound to `CreatedFor` user.
- **TTL** — transient notifications expire after 5 minutes if not delivered (channel offline, etc.).

REST channel returns an error on async push — that's correct behaviour, not a bug.

## Reference

- `internal/gateway/telegram.go` — long-poll loop, attachment download
- `internal/gateway/slack.go` — Socket Mode loop, event routing, authorisation
- `internal/gateway/slack_read.go` — `slack_read_channel` / `slack_search` backing
- `internal/gateway/commands.go` — channel-agnostic slash-command dispatcher
- `internal/gateway/rest.go` — REST handler + auth
- `internal/gateway/webhook.go` — webhook handler and Bearer token check
- `internal/memory/visibility.go` — `Audience`, including the shared-conversation rule
- `internal/notify/` — channel-agnostic dispatch
- `pkg/config/config.go` — `GatewayConfig`, `GatewayChannelConfig`
