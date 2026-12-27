# Providers

The LLM provider router. Each `[[compute.providers]]` block declares one upstream model.

## Minimum

```toml
[[compute.providers]]
label       = "openrouter"
endpoint    = "https://openrouter.ai/api/v1/chat/completions"
api_key_ref = "env:OPENROUTER_API_KEY"
model       = "anthropic/claude-sonnet-4"
```

That's enough to get a working chat agent.

## Context windows

Set `context_tokens` to the model's context window to enable request fitting immediately.
For OpenAI-compatible chat providers, you can instead set `auto_context_tokens = true`
in the provider block. An explicit positive `context_tokens` takes precedence and skips
probing. Omit `auto_context_tokens` or set it to `false` to disable detection.

Set `lean_tools = true` on a provider to fold built-ins not named in
`compute.builtin_hot_tools` behind the `tools` dispatcher on turns that start on
that provider, shrinking the wire tool list. An explicit `builtin_hot_tools` list
always takes precedence.

Detection runs in the background from startup. It looks for the exact configured model ID
in `/v1/models` and reads its `meta.n_ctx`. It can also read `default_generation_settings.n_ctx`
from `/props` when the response names the configured model or the model list contains only
that model and the properties supply no alias. If detection finds no usable window, the
provider continues as before. Lobslaw logs one warning and retries every 30 seconds. A
successful result applies to requests for the configured model and is re-checked every
5 minutes, so a restarted server's new window takes effect. A re-check that finds no usable
window keeps the last good one, so a server that stops reporting the model's window (for
example after a restart under a different alias) keeps its old window until the node
restarts. A detected window at or below the reserve turns fitting off and retries every
30 seconds.

With a known window, the agent can shorten large tool results to fit a request. **Fitting also
caps replies at `[compute.context] response_reserve_tokens` (4096 by default).** Detection
is off by default so upgrading preserves existing reply lengths. The reserve must be
positive and smaller than the detected window for fitting to take effect.

## Reasoning and thinking

OpenAI-compatible chat providers accept two optional settings. Leave them unset to preserve the endpoint's defaults. Values and support depend on the upstream model. Native Anthropic and mock drivers ignore these settings.

```toml
[[compute.providers]]
label = "local-quick"
endpoint = "http://localhost:8080/v1"
model = "qwen4-35b"
trust_tier = "local"
context_tokens = 131072
reasoning_effort = "low"

[[compute.providers]]
label = "local-deep"
endpoint = "http://localhost:8080/v1"
model = "qwen4-35b"
trust_tier = "local"
context_tokens = 131072
reasoning_effort = "high"

[compute.roles]
main = "local-deep"
preflight = "local-quick"

[[compute.chains]]
label = "quick"
steps = [{ provider = "local-quick" }]

[[compute.chains]]
label = "deep"
steps = [{ provider = "local-deep" }]
```

Assign a Hob the `quick` or `deep` chain through its model selection (`model_role` in the API). Both profiles use the same server and loaded model. These settings apply to every chat request made through that provider entry, including tool turns. Backup providers use their own settings. Separate entries have separate concurrency limits even when they share an endpoint.

`reasoning_effort` is sent as the top-level API field. For a Qwen template that supports disabling thinking, set `enable_thinking = false` on a provider entry to send `chat_template_kwargs = {"enable_thinking": false}`. Explicit `true` is also supported. An omitted value sends no template override. Check your model template's supported values before configuring them. On the inspected Qwen setup, `reasoning_effort = "off"` retained high reasoning, so use `enable_thinking = false` when you intend to disable it.

These are operator-controlled provider settings. They do not change a Hob's tool permissions, trust floor or approval requirements. Configure each endpoint explicitly because reasoning parameters are not supported by every OpenAI-compatible service.

## Capability declaration

```toml
[[compute.providers]]
label             = "minimax"
endpoint          = "https://api.minimax.chat/v1/text/chatcompletion_v2"
api_key_ref       = "env:MINIMAX_API_KEY"
model             = "MiniMax-M2"
capabilities      = ["chat"]                     # explicit: text-only
auto_capabilities = false
```

Capabilities decide which provider serves each modality builtin:

- `vision`: `read_image`
- `audio-transcription` or `audio-multimodal`: `read_audio`
- `pdf`: `read_pdf`
- `speak`: `speak`
- `image`: `generate_image`
- `video`: `generate_video`

`chat` and `function-calling` describe a provider and are shown by `list_providers`, but nothing routes on them. The embedder is configured separately in [`[compute.embeddings]`](#embeddings).

Providers with the capability are tried in order of `priority`, highest first, then in declaration order, and the [trust floor](../security/trust-tiers.md) applies to each. To pin a modality to one provider instead, name it in that modality's section:

```toml
[compute.vision]
provider = "openrouter"   # read_image always uses openrouter
```

The same `provider` key works under `[compute.audio]`, `[compute.pdf]`, `[compute.speak]`, `[compute.image]` and `[compute.video]`.

## models.dev auto-discovery

```toml
[[compute.providers]]
label             = "openrouter"
endpoint          = "https://openrouter.ai/api/v1/chat/completions"
api_key_ref       = "env:OPENROUTER_API_KEY"
model             = "anthropic/claude-sonnet-4"
auto_capabilities = true
```

When `auto_capabilities = true`, lobslaw fetches models.dev's catalog at boot and intersects all entries for that model. **Declared capabilities always win on conflict** — operator authority is preserved.

Conservative discovery: when a model name appears in multiple provider listings, the **intersection** is taken — only claim a capability when every catalog entry agrees. This guards against catalog bugs (e.g. one source incorrectly tagging MiniMax-M2 as multimodal when every other source listed it correctly as text-only).

## Trust tiers

`trust_tier` declares **how exposed your content is** when a provider handles it. It is not a role,
and it has nothing to do with which provider runs first — that is `roles.main` and `backup`.

```toml
[[compute.providers]]
label      = "ollama"
trust_tier = "local"          # 100

[[compute.providers]]
label      = "anthropic"
trust_tier = "private"        # 50

[[compute.providers]]
label      = "my-vps"
trust_tier = 60               # between private and local

[[compute.providers]]
label      = "openrouter"
trust_tier = "public"         # 1
```

**Higher is more trusted.**

| Name | Value | Meaning |
|---|---|---|
| `local` | 100 | inference on hardware you control; content never leaves the host |
| `private` | 50 | a third party under a contract excluding training on submitted data |
| `public` | 1 | anything else |
| — | 0 | reserved: *unset*. Never write it |

You can write a name or a number. The names are reserved points on the scale, and numbers exist for
the cases they do not fit — a model on a VPS you rent is not `local`, because the hardware is
somebody else's, and it is plainly better than a public API with no contract. `trust_tier = 60` says
exactly that.

An unrecognised **name** is a config error, not a new tier. A number outside 1–100 is a config error
too. Both fail at boot with the offending value named.

### The floor

Set a floor in `SOUL.md` and providers below it are never used:

```yaml
config:
  min_trust_tier: private     # or 50
```

Every provider at or above the floor is eligible. Everything below is refused — including as a
*backup*, which is the case that matters: failover exists to rescue a turn when the primary fails,
and without the floor it would rescue it onto whatever provider happened to be next.

The floor is enforced on the chat chain, on every modality chain (vision, audio, PDF, speak, image
— a vision provider is handed your image, and a speak provider the text of the reply), and at boot.
A provider below the floor stops the node starting, so you find out from a config error rather than
from a turn.

### If you omit it

An omitted `trust_tier` means *nobody said*, not *public*. That is fine while no floor is set. The
moment you set `min_trust_tier`, every provider needs an explicit tier or the node refuses to start
— an undeclared tier is not evidence of a high one.

`min_trust_tier` itself, unset, means no floor at all.

### What it does not do

The floor governs where content goes **among the providers you configured**. It says nothing about
what a provider does with your content after receiving it, and it cannot: `trust_tier` is your
assertion about a contract, not something lobslaw can verify.

## Endpoints

`endpoint` should be the full URL up to and including the chat completions path. Common forms:

| Provider | Endpoint |
|---|---|
| OpenRouter | `https://openrouter.ai/api/v1/chat/completions` |
| Anthropic | `https://api.anthropic.com/v1/messages` |
| OpenAI | `https://api.openai.com/v1/chat/completions` |
| MiniMax | `https://api.minimax.chat/v1/text/chatcompletion_v2` |
| Local Ollama | `http://localhost:11434/v1/chat/completions` (requires `egress_allow_private_ranges = true`) |
| vLLM / TGI | whatever you wired |

The endpoint hostname is automatically added to the `llm` egress role's allowlist.

## Embeddings

```toml
[compute.embeddings]
endpoint    = "https://openrouter.ai/api/v1/embeddings"
api_key_ref = "env:OPENROUTER_API_KEY"
model       = "openai/text-embedding-3-small"
dimensions  = 1536
```

The embedder is used for episodic memory recall, semantic search, and dream synthesis. Match `dimensions` to your model — mismatches will silently produce garbage results.

If you change embedding model after data already exists in the index, run:

```bash
lobslaw backfill-embeddings --config config.toml
```

This re-embeds every record with the new model. Without it, recall quality collapses.

## Roles

A role names the provider used for one kind of work. Write a provider label, or a table to add a timeout:

```toml
[compute.roles]
main         = "openrouter"
preflight    = "fast-model"
summariser   = "fast-model"
command_risk = { provider = "fast-model", timeout = "15s" }
```

| Role | Used by | When unset |
|---|---|---|
| `main` | the user-facing turn, and the research planner and synth | the first `[[compute.providers]]` entry |
| `preflight` | judging each turn's complexity and domains for [chains](#chains), and deciding whether a message belongs with the running turn under `queue_mode = "smart"` | `main` |
| `summariser` | conversation compaction and titles, and memory consolidation | `main` |
| `review` | the post-turn review that decides whether anything is worth keeping | `main` |
| `command_risk` | a second opinion on shell commands the classifier cannot read | no model is asked |

These are the only roles, and any other key under `[compute.roles]` is ignored. A label that names no provider stops the node starting. A role's `timeout` overrides `[compute] model_timeout` for that role.

`council_review` has no role: it asks the providers the agent names, or every configured provider in label order, up to four. Research workers run on the same agent loop as an ordinary turn. See [Council](../features/council.md) and [Research](../features/research.md).

## Chains

A chain names where a turn starts and, optionally, steps that rework its answer on other providers.

```toml
[[compute.chains]]
label = "claude"
steps = [{ provider = "claude-direct" }]

# Answer on the local model, then have Claude improve the reply.
[[compute.chains]]
label = "local-then-claude"
steps = [{ provider = "local" }, { provider = "claude-direct", role = "reviewer" }]
```

The first step runs the whole turn, tools included. Each later step runs once on the answer, using
its `prompt_template` or a default "improve this reply" prompt. If a later step fails, the reply
from the step before it is kept.

A chain is used when:

- **A hob names it.** Set the hob's model in the Hearth or console (`model_role` in the API). Its
  turns start on that chain without asking the preflight model, and keep it when resumed after an
  approval. Only chains in this config can be chosen.
- **Its `trigger` matches,** from the preflight model's judgement of complexity and domains.
- **It is `default_chain`.**

Otherwise the turn starts at `roles.main`. A chain is held to the soul's `min_trust_tier` and its
own `min_trust_tier` at every step, including any backup a step fails over to. A chain that fails a floor is skipped and the turn routes as
if it were not named.

## Reference

- `internal/compute/providers.go` — `ProviderRegistry` + capability matching
- `internal/modelsdev/` — catalog fetcher + cache
- `internal/compute/capability_modelsdev.go` — auto-capability merger
- `pkg/config/config.go` — schema (`ProviderConfig`, `ComputeConfig`)
