# Channels

lobslaw exposes the agent loop to users through **channels**. Today there are REST, an optional browser console, and Telegram. Channels are configured under `[[gateway.channels]]` in `config.toml`; you can mix and match.

## REST

Enable the gateway and configure authentication for REST. It mounts on the gateway HTTP port (8443 by default) at:

- `POST /v1/uploads` — upload image/audio bytes with a valid JWT; return an upload ID
- `POST /v1/messages` — send a message, get a reply
- `GET /v1/plan` — see what's scheduled and in-flight (401 without authentication when `require_auth` is on or the default scope is empty)
- `GET /v1/prompts/{id}` / `POST /v1/prompts/{id}/resolve` — inspect or answer a confirmation
- `GET /v1/capabilities` — which surfaces this node has (does not grant access)
- `POST /v1/session` — exchange a JWT for a login cookie; `DELETE /v1/session` revokes it
- `GET /healthz`, `GET /readyz` — health probes (ungated)
- `GET /readyz/raft` — ungated readiness probe for orchestrators; applies `/readyz` checks, then requires a local Raft voter with a known leader. Followers must successfully probe the current leader with a matching member ID and have a durable FSM watermark at least as high as the leader’s reported durable FSM watermark. Missing or failed probes fail closed. Leaders must have completed a post-election Raft barrier in their current term. Results are cached for up to one second; leader probes have a one-second timeout. Returns 200 with `{"status":"ready"}` or 503 with a status word (`starting`, `agent-not-configured`, `not-voter`, `no-leader` or `catching-up`), without indexes, member IDs or addresses. Nodes without local Raft use the same checks as `/readyz`.

`lobslaw init` enables the gateway only when you supply explicit asymmetric JWT settings,
or when you explicitly pass `--anonymous-rest` for local development.
For authenticated REST, configure your issuer and its JWKS endpoint:

```toml
[gateway]
enabled = true

[[gateway.channels]]
type = "rest"

[auth]
issuer = "https://issuer.example"
jwks_url = "https://issuer.example/.well-known/jwks.json"
require_auth = true
allow_hs256 = false
```

Obtain a JWT from that issuer and set `LOBSLAW_TOKEN` for the curl examples below.
Init creates no JWT signing keys or user credentials. See
[init setup](GETTING_STARTED.md#1-lobslaw-init) for explicit flags and non-interactive environment variables.

A body field named `user_id` is ignored. Who you are comes from the Bearer token or the login cookie, resolved to `[[user]].id`. To enrol a browser user, declare them under `[[user]]` with `[[user.channels]] type = "rest"` and `address` equal to their JWT `sub`. Logging in does not make them an operator.

### Conversations over REST

By default each `POST /v1/messages` is independent — the agent starts from a blank thread every time. That's what you want for scripts and automations firing unrelated one-shot requests.

To hold an actual conversation, pass a `session_id`. Requests sharing one get the prior exchange replayed into the turn, and the transcript is stored in the cluster, so it survives restarts and node failover:

```bash
curl -X POST https://localhost:8443/v1/messages \
  -H 'Content-Type: application/json' \
  -H "Authorization: Bearer $LOBSLAW_TOKEN" \
  -d '{"message": "my name is james", "session_id": "cli-42"}'

curl -X POST https://localhost:8443/v1/messages \
  -H 'Content-Type: application/json' \
  -H "Authorization: Bearer $LOBSLAW_TOKEN" \
  -d '{"message": "what is my name?", "session_id": "cli-42"}'
```

Pick the id yourself — anything stable and unique per conversation, containing no `:` or `/` (both are rejected with a 400). Reusing an id resumes that conversation; a fresh id starts a new one.

Session ids are scoped to the authenticated caller, so two users who both pick `default` get two separate conversations and neither can read the other's. Anonymous callers share one identity and namespace — if REST is reachable by more than one person, authenticate it. Anonymous access requires `require_auth = false` and an explicit non-empty `gateway.anonymous_rest_scope` such as `public`. An empty or blank effective REST scope requires authentication even from loopback; `allow_remote_anonymous` cannot override it. Anonymous (tokenless) requests are accepted only from this machine; requests from other hosts are refused with a 401 unless you set `allow_remote_anonymous = true` under `[gateway]`, which is meant for nodes fronted by an authenticating proxy that verifies callers itself.

## Browser console

Off by default. `--all` enables it. Enable it with `--ui-web` or:

```toml
[ui-web]
enabled = true
# Required when this node does not run compute: cluster gRPC of a compute node.
# backend = "compute-1:7443"

[auth]
require_auth = true
```

Then open the gateway HTTP port in a browser (8443 by default). Sign in with an enrolled JWT. To obtain a code from the CLI, set `LOBSLAW_LOGIN_TOKEN` to your enrolled JWT and run `lobslaw login --config <path>` (or supply `--token`). Type the 16-digit code in the browser. Codes expire after five minutes and work once; repeated wrong codes are logged as a warning. There is no self-signup: the person must already be in `[[user]]`. Assistants cannot mint sign-in codes, even in an operator's direct chat; use the CLI or browser so credentials never enter model context.

Loopback connections do not bypass authentication: a reverse proxy can make a remote browser appear to connect from localhost. The old **Continue on this computer** shortcut is no longer offered.

Browser sessions last 30 days and survive gateway/container restarts when
`[cluster].data_dir` is persistent. Each web node saves a private session snapshot
at `<data_dir>/auth/browser-sessions.json`; only hashes of the random cookie tokens
are stored. Logout is persisted, expired sessions are rejected, and current user
enrollment and roles are checked on each request. Sessions are local to the web
node, not replicated across web nodes. A node without a data directory uses
ephemeral sessions. Existing in-memory logins need one new sign-in after upgrading.

### Install on a phone

Serve the console at a stable **HTTPS** address with a certificate trusted by the
phone, either directly or through a TLS reverse proxy. A plain LAN HTTP address
does not support service workers or full PWA installation. Behind a proxy, forward
the original host and set `X-Forwarded-Proto: https` so login cookies are secure.

- **iPhone/iPad:** open in Safari, choose **Share → Add to Home Screen**.
- **Android:** choose **Install Lobslaw** in the console, or **Install app** in the
  browser menu. The installed app uses Lobslaw's name and home-screen icon.

The service worker caches the public application shell. An offline launch shows a
reconnection screen; conversations, API responses and credentials are not cached
by the worker, and messages/approvals are never queued for later replay. A network
outage is shown as a connection problem rather than a sign-out. Updates wait for
**Reload to update**, so finish active chats and save drafts before applying one.

### Selective push notifications

Choose **Enable notifications** in the signed-in console and grant the browser's
permission. On iPhone/iPad this must be done inside the installed Home Screen app
(iOS 16.4+). Preferences are per device; **Disable notifications** unsubscribes that
device. Logging out revokes subscriptions associated with that browser session.

Lobslaw sends push for approval/attention requests, failed work, explicit agent
`notify` calls, and completed routines configured with `notify_on=always`.
Ordinary replies and quiet routine completions do not generate push. Notifications
show the agent's name and open its conversation or the relevant task. The browser
uses the agent's cached avatar when available; OS presentation varies, and the
application identity remains Lobslaw. Public avatar artwork and an opaque,
session-expiring notification audience marker are cached; the marker grants no
API access. Logout and account changes clear the marker and unsubscribe the
browser. Already queued messages for an old audience display only a generic
notice, never the previous account's private text or task link.

Subscriptions, VAPID credentials and delivery receipts survive restarts in the
web node's private `<data_dir>/auth/web-push.json`. Browser-vendor delivery uses
encrypted Web Push through the egress proxy, restricted to Google, Mozilla and
Apple push endpoints. Expired subscriptions are removed, transient failures back
off, and stable event tags coalesce retries. Phone delivery requires an active
subscription, HTTPS, and connectivity; this is not a guarantee of immediate OS
delivery. The web node reads a paginated notification index every 15 seconds,
including through a remote compute backend. The index is updated atomically with
inbox state, independently of the console's recent-activity window. Outstanding
attention candidates remain indexed until their state changes; terminal outcomes
are eligible for 24 hours, and explicit notifications also respect their TTL.
Each page is bounded, and a failed evidence read defers that candidate without
discarding delivery receipts or blocking unrelated notifications.

The audience-bound push protocol requires the updated app and worker. After an
upgrade from the earlier unbound protocol, use **Reload to update**, then enable
notifications again. The VAPID identity is preserved, but legacy device bindings
are not allowed to receive private payloads.

### Recurring agent work

With the scheduler and compute-teams enabled, ask a named agent to do work on a
schedule: "Every weekday at 9am Europe/London, check the assigned work and let me
know the outcome." The agent uses `schedule_create`, and must return its saved
routine id. Prompts are self-contained instructions, not inherited chat history.

Each occurrence enters that agent's durable task queue. Results and approvals
appear in its conversation even after closing the app. Replaying the same
occurrence does not create another task; an outstanding occurrence suppresses
overlapping runs. Missed intervals are coalesced by the scheduler rather than
replaying an entire outage's backlog. Runs retain the original human owner and
recheck the bot and current roles before execution.

- `schedule_list` / `schedule_get`: inspect instructions, timing, last dispatched
  inbox item, errors and checkpoint.
- `schedule_update`: pause/resume, edit instructions/timing, or save a bounded
  checkpoint for the next occurrence. The next run receives that checkpoint and
  an excerpt of the previous outcome; full evidence remains in the inbox.
- `schedule_delete`: stop future occurrences. Already queued work has its own
  cancellation controls.
- `notify_on=always`: announce each completed outcome, when the user requests it.
- `notify_on=match` (default): keep ordinary outcomes quiet; the agent can call
  `notify` for a meaningful change or a question needing attention.
- `notify_on=never`: quiet outcomes. Required approvals and failures still surface.

Use an explicit IANA timezone for daily work; otherwise the caller's timezone or
UTC applies. Old bot-owned routines without a saved human owner must be recreated
from an authenticated conversation. Recurring instructions use the agent's
existing tools and access; they do not grant new integrations or credentials.

### Hearth schedules and progress

With the Hearth enabled (see the [Hearth guide](../../web/HEARTH.md#enable-on-a-node)),
people create schedules under **Schedules**, **New schedule**. The cadences are:

- **Once**: one run at a date and time in the future, no more than a year ahead.
  Once that run is dispatched or skipped, the schedule is complete and never runs
  again. **Run now** does not use it up. A time that does not exist on that date
  because the clocks change is refused.
- **Daily**, **Weekdays** (Monday to Friday) and **Weekly** (Mondays).
- **Custom**: one or more days of the week.

Each schedule keeps an IANA time zone. The form starts with the browser's zone; a
schedule or workspace with no zone runs in UTC. Before saving, the form shows the
next four runs, or the single run of a **Once** schedule. Schedules saved before
**Once** and **Custom** existed load unchanged.

Hobs can show what they are doing with the `post_hob_progress` tool. It takes
`step`, one line of up to 120 characters, and an optional `percent`, a whole number
from 0 to 100. The console shows it on the job card, under the hob in the channel
list, in **Underway** and on **Team**. Only a named hob acting for its owner can
call it, for its current task or its private conversation with the owner. Step
text with control characters, bidi marks or line separators is refused. The tool
needs no confirmation.

The Hearth node keeps only the latest report for each task or conversation, up to
32 per owner, in memory. A report is dropped when its job ends, after 30 minutes
without an update, or when the node restarts; the job card then falls back to step
counts. A hob with an explicit tools list needs `post_hob_progress` added, as it
would `post_hob_delivery`.

### Console access and tasks

If the node is reachable on more than loopback, `require_auth` is mandatory: the process refuses to start without it. A binary built without `make web` still starts; the console is simply missing and the log says so.

When compute-teams is off (the default), you get a single-assistant chat with inline approval buttons. Named bot rooms are conversational by default; `/task <instructions>` explicitly starts durable work, and the model can queue work with `task_create` or delegate it. Tasks link to **Task approvals** when an operation or budget needs your decision. If compute is not on this node, set `[ui-web].backend` to a compute node's cluster address. Teams, records, conversations and approvals are served by that backend over cluster mTLS; enable `compute-teams` on the backend to expose its teams without adding local compute to the web node. Login and static assets remain on the web node. A backend outage means unavailable, not deleted history.

In the team console, open **Task approvals** for bot-room, delegated or queued work waiting on you.
The page shows the task's actor, pending operation, state, expiry and budget
consumption. You can approve once, grant an offered operation/category for that
task, deny, or add a bounded budget allowance. Approval queues the saved task for
its worker; **ready** does not mean it has executed. Refresh or use the next-page
button to inspect older tasks. Task approval remains available after closing the
chat that initiated the work.

An **outcome unknown** task may already have produced external effects. Recovery
is offered only when a saved checkpoint is available and requires acknowledging
possible duplicate effects, then a fresh approval. **Close without replay** closes
an uncertain task without running it again; it cannot undo effects already made.
When **Retry** is available, acknowledge possible duplicate effects to start
from the beginning with the same task and inbox assignment. Hearth retains
the earlier attempt's receipts. Retry requires data contract 15 and is
available up to three times per task.
Cancelling running work prevents further authorisation but cannot undo effects
already started. Decisions are revision checked; reload a changed task before
deciding again.

Task links open that task directly, even when it is on an older list page.
Completed tasks retain the result plus **Transcript and execution receipts**,
including resumed work. Receipts distinguish actual dispatch from refused,
approval-paused, budget-paused and uncertain attempts. A handler marked executed
may still return a failure. In a bot room, **Conversation and task history** lets
you inspect retained coordinator conversations and task transcripts.

Signing out cancels all active browser streams. Images in model replies appear
as links that you choose to open, rather than loading automatically. Tool
receipts distinguish returned results from attempts that may have been refused,
paused or failed; a returned result alone does not prove the requested external
effect succeeded. Older inbox records show tool attempts because they lack
per-call execution evidence.

### Reviewing learned proposals

Open `/learned` in the console. It shows proposals and amendments awaiting your
review, including proposals authored by bots you own. Your account also needs
policy permission for `command:exec` on `learned`, as it does for Telegram's
`/learned` command. Being an operator does not give access to somebody else's
proposals.

One proposal is open at a time; the **Proposal 1 of 5** menu lists the others.
The page says where the proposal came from, shows any warnings, and shows all
instructions and reference files, current and proposed, with changed lines
marked. Tick the box to say you have read it, then choose **Good idea, keep it**
or **No thanks**. Turning down an amendment leaves the approved version in use.
The reply reports whether activation succeeded, is pending on a compute node,
or failed; recorded approval alone is not proof of activation.

If the proposal changed while you were reading it, the decision returns a
conflict. Use **Read it again**, check the new content and tick the box again.
The console never retries a decision by itself or approves newer content from an
older reading. **Task approvals** remain separate: allowing a task
to continue does not approve a learned skill for activation.

## Telegram

lobslaw supports two transports for Telegram: **poll** (outbound-only long-polling, right for personal deployments) and **webhook** (inbound HTTPS, right for cloud deployments with a stable public URL).

### Setup

1. **Create the bot** with `@BotFather` on Telegram. Message it `/newbot` and follow the prompts. Copy the token it gives you.

2. **Put secrets in `.env`** (the file `lobslaw init` created under `~/.config/lobslaw/`, chmod 0600):

   ```
   TELEGRAM_BOT_TOKEN=8417394926:AAG...
   # Only needed in webhook mode:
   # TELEGRAM_WEBHOOK_SECRET=$(openssl rand -hex 32)
   ```

3. **Add a channel block** to `config.toml`:

   ```toml
   [[gateway.channels]]
   type          = "telegram"
   mode          = "poll"                       # or "webhook"
   bot_token_ref = "env:TELEGRAM_BOT_TOKEN"
   # secret_token_ref = "env:TELEGRAM_WEBHOOK_SECRET"   # webhook mode only

   [gateway.channels.user_scopes]
   "<your-telegram-user-id>" = "owner"
   ```

4. **Restart** the node. You should see `telegram: long-poll loop starting` in the logs (poll mode) or the bot receive your `setWebhook` call (webhook mode).

### Task notifications, console links and replies

Enable selective notices on the Telegram channel and set the address you actually
open in a browser. A local IP with HTTP works for these links; Telegram poll mode
does not need a public domain or a publicly accessible HTTPS endpoint.

```toml
[ui-web]
enabled = true
public_url = "http://192.168.5.137:8443"

[auth]
require_auth = true

[[gateway.channels]]
type = "telegram"
mode = "poll"
bot_token_ref = "env:LOBSLAW_TELEGRAM_BOT_TOKEN"
notify_tasks = true

[gateway.channels.user_scopes]
"123456789" = "owner"
```

Add `{ type = "telegram", address = "123456789" }` to the intended enrolled
`[[user]]` record's `channels` array, preserving its other bindings. Use the
numeric user id of a **private chat**, not a group id or a mutable username. That
person must open the Telegram bot and press **Start** before it can contact them.
For Docker Compose, set the token in `deploy/docker/.env`; it is passed into the
container as `LOBSLAW_TELEGRAM_BOT_TOKEN`.

Notices use the same selection as PWA push: attention requests, failures, explicit
agent notifications, and routine outcomes requested with `notify_on=always`.
Each message names the agent and includes an **Open in Lobslaw** button plus the
plain console URL. Task outcomes link directly to their record; other messages
link to the agent's conversation. Links contain no login credentials. A local-IP
link needs LAN/VPN access from the phone, while Telegram messages themselves work
wherever Telegram is reachable.

Use Telegram's **Reply** action on a notice to discuss it with that agent. Replies
are routed by a stored message id, not by names or task ids parsed from the text.
The mapping is checked against the current user and bot owner and survives
restarts. Follow-up replies to the agent's answer stay in the same isolated
thread. These messages are conversation, not an approval of a pending task;
use the linked console for task decisions. Ordinary unthreaded Telegram messages
continue to reach the user's coordinator.

During the owner's Hearth quiet hours, task notices are held rather than sent.
When quiet hours end, only notices that are still eligible are delivered; ones
that have expired or are older than a day in the meantime are not.

Notification receipts and bounded reply mappings use the persistent channel-state
store; task notices require that store on the Telegram gateway. Only the leader
delivers when a leader gate is available. Normal restarts do not replay saved
deliveries. Telegram provides no send idempotency key, so a lost API acknowledgement
can still produce a retry duplicate. New activation skips historical completed
outcomes but includes outstanding attention requests. `notify_tasks` defaults to
false, and can be switched off without disabling ordinary Telegram chat.
Receipts for events that remain eligible are never evicted by the inactive-history
cap. Retirement happens only after a complete successful index scan, and it never
moves the activation watermark. Reply mappings have a separate bounded lifetime.

### Poll vs webhook

| Mode | Needs public HTTPS? | Best for |
|---|---|---|
| `poll` | No | Personal / homelab deployments behind NAT |
| `webhook` | Yes (valid TLS cert) | Cloud-hosted bots with a stable public URL |

Poll mode makes only **outbound** calls to `api.telegram.org` — the bot never accepts inbound connections. Webhook mode is what you'd run behind a load balancer with a registered domain.

If you pick webhook mode, register the webhook once after the node is running:

```bash
curl -X POST "https://api.telegram.org/bot$TELEGRAM_BOT_TOKEN/setWebhook" \
  -d "url=https://your-public-host/telegram" \
  -d "secret_token=$TELEGRAM_WEBHOOK_SECRET"
```

## User authorization

By default, the gateway rejects Telegram users who aren't explicitly allowed. You authorize users by listing their Telegram **user_id** (not username) in `[gateway.channels.user_scopes]`:

```toml
[gateway.channels.user_scopes]
"6972251926"  = "owner"
"1234567890"  = "family"
```

`[gateway] anonymous_rest_scope` overrides `unknown_user_scope` for REST only
when non-empty. When omitted or empty, REST uses `unknown_user_scope` for backwards
compatibility. Whitespace-only overrides select strict mode. Telegram and Slack
always use `unknown_user_scope`, so a REST-only `public` scope does not admit
unmapped messaging users. `require_auth = true` still requires authentication.

Empty or blank `gateway.unknown_user_scope` enables strict mode for messaging channels
and for REST when `anonymous_rest_scope` is not set. The values
`denied`, `deny`, `none` and `reject` are reserved rejection words (case-insensitive, with surrounding whitespace ignored). They reject
unmapped Telegram and Slack users and require authentication for REST requests using that fallback, even when
`require_auth = false`. Startup logs state that unknown users are rejected.
Other scope names grant access subject to policy, including wildcard rules; a
scope name alone does not restrict tools. Empty or whitespace-only channel mappings
reject the sender without falling through to the default scope.

The value is a lobslaw security scope. `owner` typically has full access; `family` or `public` can be restricted via policy rules. An unknown user is dropped silently unless you set `unknown_user_scope` under `[gateway]`:

```toml
[gateway]
unknown_user_scope = "public"   # or leave empty for strict mode
```

**Pick user_id, not username.** Telegram usernames are mutable — users can change their `@handle` at any time. `user_id` is a stable int64 assigned at account creation and never changes.

### Finding your Telegram user_id

Three easy ways:

1. **Message `@userinfobot`** on Telegram. Send anything, it replies with your user_id (and first_name + username).
2. **Message `@RawDataBot`** — dumps the full update JSON Telegram sends for your message, user_id included.
3. **Telegram Desktop → Settings → Advanced → Export data** — user_id is in the `personal_information.user_id` field of the export.

If you've already configured the bot with your token but haven't added your user_id yet, a less-convenient fourth option: message your bot, then check the lobslaw logs for a line like:

```
WARN telegram: no scope authorised for user — dropping user_id=6972251926 username=yourhandle
```

### Conversation memory

Each Telegram chat is one durable conversation, automatically — no setup. The transcript is stored in the cluster, so the bot still remembers the thread after a restart, an upgrade, or a failover to another node. Retention targets `gateway.session_max_messages` (default 200). Messages outside the running summary can stay until the chat reaches twice that target, giving compaction time to catch up.

Two caveats worth knowing:

- Only the node holding raft leadership can write transcripts. If a message is handled by a follower, the bot stays coherent for that conversation but those turns won't survive a restart. Single-node deployments never hit this.
- A chat that outgrows the model's context window will still fail; the transcript is kept, but nothing summarises it down yet.

## What Telegram gives us (and doesn't)

Each inbound message carries:

| Field | Stable? | Notes |
|---|---|---|
| `user_id` | **Yes** | int64, assigned at account creation, never changes |
| `username` | No | User can change or remove their `@handle` at any time |
| `first_name`, `last_name` | No | Display only, user-mutable |
| `language_code` | Per-message | BCP 47 locale hint from the user's client |
| `is_bot`, `is_premium` | Sometimes | Flags |

Telegram's Bot API does **not** give us:

- **Phone number** — only when the user explicitly taps a `requestContact` keyboard button and shares it. Not available on normal messages.
- **Email address** — never.

That's why `user_scopes` keys on `user_id`: it's the only identifier that's both stable and present on every message.


REST images and audio use a two-step flow: send raw bytes to `/v1/uploads`
with a supported media `Content-Type`, then include `upload_ids: ["upload-…"]`
in `/v1/messages`. Both requests require a valid JWT for the same user and must
reach the same gateway process. Upload IDs expire after one hour and do not
survive restart. See [upload examples and limits](configuration/channels.md).
