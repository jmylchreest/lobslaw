# Agent Loop

How `internal/compute/agent.go` composes every Phase 5 primitive into one turn.

## TL;DR

One turn = one user message → (maybe several LLM calls + tool invocations) → one assistant reply. The agent loop is the composition site; every primitive below it (resolver, LLM client, executor, budget, hooks, sandbox, memory) was built as a leaf so this loop can stay narrow.

```mermaid
flowchart TB
  subgraph Turn["One turn"]
    A[Channel receives user message] --> B["RunToolCallLoop<br/>(ProcessMessageRequest)"]
    B --> C[Seed messages:<br/>system + history + user]
    C --> D[["Fit and dispatch to an eligible provider"]]
    D -- Response --> E{Response has<br/>ToolCalls?}
    D -- Context overflow --> R{Recovery available?}
    R -- Yes --> S[Fold a bounded batch and retry once]
    S -- Response --> E
    R -- No --> X[Try another eligible provider or report overflow]
    S -- Still too large --> X
    E -- No --> N[Run later chain steps]
    N --> O[Store selected answer in final assistant message]
    O --> F[Return assistant Reply]
    E -- Yes --> U[Mark saved continuation uncertain]
    U --> G{For each<br/>ToolCall}
    G --> H[Budget.RecordToolCall]
    H --> I{Exceeded?}
    I -- Yes --> J[Return NeedsConfirmation with audience in continuation]
    I -- No --> K[Executor.Invoke<br/>policy + hooks + sandbox]
    K --> L[Record egress bytes]
    L --> GC[Drain generation costs<br/>into turn budget]
    GC --> M[Append tool-role msg<br/>with ToolCallID]
    M --> CP[Save private continuation and routing floor after the complete batch]
    CP -.loop.-> D
  end
```

Hard cap at `MaxToolLoops` (default 24) prevents a model stuck in an infinite tool-call loop from burning the budget. The limit applies to the whole turn across approvals; resuming finishes the pending batch and uses only the remaining rounds.

Fresh and resumed tool calls drain generation costs before confirmation or error
handling. Existing budget checks request confirmation on exceedance before the
next tool or LLM call, in every round, so a generation that crosses the spend cap
stops the rest of its batch for approval; Telegram and Slack send files already
made with the prompt, since the resumed leg only returns its own. A final drain on
every exit precedes the reported `BudgetState` snapshot; draining prevents
duplicate charges.

## Component diagram — Phase 5 pieces and how they connect

```mermaid
flowchart LR
  subgraph Input
    Channel["Channel handler<br/>(Phase 6)"]
  end

  subgraph AgentCore["internal/compute — agent core"]
    Loop["Agent.RunToolCallLoop"]
    Resolver["Resolver<br/>(5.1)"]
    Budget["TurnBudget<br/>(5.3)"]
    Promptgen["promptgen.Generate<br/>(5.5 in pkg/promptgen)"]
    Pricing["pricing.EstimateCost<br/>(5.2c)"]
  end

  subgraph Provider["LLM provider"]
    ProviderIface["LLMProvider interface<br/>(5.2)"]
    ClientReal["LLMClient<br/>(OpenAI-compat HTTP)"]
    ClientMock["MockProvider<br/>(tests — 5.2b)"]
    ProviderIface -.implements.- ClientReal
    ProviderIface -.implements.- ClientMock
  end

  subgraph Downstream["Phase 4 stack"]
    Exec["Executor<br/>(Phase 4.3)"]
    Policy["Policy Engine<br/>(4.2)"]
    Hooks["Hook Dispatcher<br/>(4.4)"]
    Sandbox["Sandbox Apply<br/>(4.5)"]
  end

  subgraph Persistence["Phase 3 stack"]
    Memory["Memory.Search<br/>+ eventual Reranker"]
  end

  Channel --> Loop
  Loop --> Promptgen
  Loop --> Resolver
  Loop --> Budget
  Budget --> Pricing
  Loop --> ProviderIface
  ClientReal -- HTTPS --> External["OpenAI / Anthropic /<br/>Ollama / OpenRouter"]
  Loop --> Exec
  Exec --> Policy
  Exec --> Hooks
  Exec --> Sandbox
  Loop --> Memory
```

## The turn sequence in detail

```mermaid
sequenceDiagram
  autonumber
  participant User
  participant Channel as Channel handler (6+)
  participant Agent as Agent.RunToolCallLoop
  participant PG as promptgen.Generate
  participant LLM as LLMProvider.Chat
  participant Budget as TurnBudget
  participant Exec as Executor.Invoke
  participant Policy
  participant Hooks
  participant Sandbox
  participant Tool as target subprocess

  User->>Channel: message
  Channel->>PG: Generate(soul, tools, context, ...)
  PG-->>Channel: system prompt
  Channel->>Agent: RunToolCallLoop(req)
  Note over Agent: Resolve the user time zone before creating the tool identity, on fresh and resumed turns

  loop until text-only response or MaxToolLoops
    Note over Agent: PreLLMCall hook (if wired)
    Note over Agent: Fit the request to the selected provider
    opt Fit refuses or the provider rejects the prompt length
      Agent->>LLM: Fold a bounded batch using chat with tools disabled
      LLM-->>Agent: Derived notes
      Agent->>Budget: Charge the fold before retrying
      Note over Agent: Rebuild the request with the notes and preserved live user input
    end
    Agent->>LLM: Chat(messages + tools)
    Note over LLM: Optional shared provider slot: queued until free or the attempt times out, held through body consumption
    LLM-->>Agent: ChatResponse{content, tool_calls, usage}
    Agent->>Budget: RecordCostUSD(pricing.EstimateCost(usage))
    Note over Budget: exceed → NeedsConfirmation

    alt text-only
      Note over Agent: Run later chain steps; store selected answer in final assistant message
      Agent-->>Channel: Reply + BudgetState
    else tool_calls
      Note over Agent: Mark any private continuation uncertain before dispatch
      loop each tool call
        Agent->>Budget: RecordToolCall
        alt budget exceeded
          Budget-->>Agent: BudgetDecision{Exceeded}
          Agent-->>Channel: NeedsConfirmation
        else within
          Budget-->>Agent: Within
          Agent->>Exec: Invoke(ToolCall)
          Exec->>Exec: hardlineCheck(params)
          Note over Exec: compiled-in floor, before policy<br/>so it cannot be configured away
          Exec->>Policy: Reject tool-policy denials before hooks
          Exec->>Hooks: PreToolUse (fresh calls only)
          Hooks-->>Exec: effective input or block
          Exec->>Exec: recheck hardline on effective input
          Exec->>Policy: Evaluate(claims, tool:exec, tool)
          Policy-->>Exec: allow
          Exec->>Exec: exposure + outbound risk use the bot setting; private provenance always requires per-call approval
          Note over Exec: always/session allows cannot bypass exposure;<br/>resume retains the prepared call and both markers
          Exec->>Exec: separate sensitive-path confirmation
          Exec->>Exec: classify command; retain full and unapproved labels
          Exec->>Policy: Evaluate(claims, gate action, per-call resource)
          Note over Exec,Policy: command_risk sees full labels;<br/>approval-mode fallback sees unapproved labels
          Note over Exec,Policy: the per-tool gate: memory:write for<br/>memory_write, shell:run for the command
          Policy-->>Exec: allow or require_confirmation
          opt require_confirmation
            Exec->>Exec: Check session approval in durable store if wired, otherwise local map
            Note over Exec: durable revocation and expiry apply on every check;<br/>a missing grant pauses for confirmation
          end
          Exec->>Sandbox: Apply(cmd, policy)
          Note over Sandbox: may reexec via sandbox-exec<br/>for NoNewPrivs/Landlock/seccomp
          Sandbox-->>Exec: cmd ready
          Exec->>Tool: run
          Tool-->>Exec: stdout + stderr + exit
          Exec->>Exec: include untrusted output in the runner exposure accumulator
          Exec->>Hooks: PostToolUse
          Exec-->>Agent: InvokeResult
          Agent->>Budget: RecordEgressBytes
          Agent->>Budget: RecordCostUSD(each drained generation cost)
          Note over Agent,Budget: also after resumed calls, before confirmation or error handling
          Note over Agent: append tool-role message<br/>with ToolCallID + wrap-untrusted(output)
        end
      end
      Note over Agent: Save private continuation and routing floor after the complete batch
      Note over Agent: loop back to LLM
    end
  end

  Agent-->>Channel: ProcessMessageResponse
  Channel-->>User: reply
```

## Context budget

Browser turns with a local journal attach a server-owned `turn.CheckpointSink`.
The loop saves `EncodeContinuation` after each complete tool batch, independently
of the optional model-generated context notes below. This carries the exact
messages, spent budget, bot restrictions, audience, routing floor and runtime provenance. Before
another batch or approval resume, the loop durably marks the previous snapshot
uncertain, so a crash cannot hide possible later effects; if that write fails,
execution stops. A failed save after a batch is only logged: the snapshot is
already retired, so the turn continues without a resume point. Partial batches never replace it. The loop consumes the
context sink before dispatching tools, preventing child turns from replacing the
parent's snapshot. This context-only sink does not cross remote runner RPCs.
See [resumable chat](RESUMABLE_CHAT.md) for retention and recovery limits.

Replayed history is bounded before it reaches the wire, by
`compute.ContextBudget` in `seedMessages`. It lives on the agent rather than the
channel so REST, Telegram, and scheduler-originated turns all inherit one policy.

Without it, conversation cost is **quadratic in conversation length** — every
turn re-sends every previous turn — and a single replayed tool result can be as
large as `Executor.MaxOutputBytes` (10 MB).

Two knobs, both on by default:

| Knob | Default | Effect |
|---|---|---|
| `tail_tokens` | 12% of a known window, otherwise 4,000 | Soft target for replayed history. A durable row stays eligible until a summary covers it. |
| `history_tool_result_bytes` | 512 | Truncates replayed tool results before planning the replay boundary. |

```toml
[compute.context]
tail_tokens               = 4000
history_tool_result_bytes = 512   # explicit 0 disables either bound
```

Order matters: elision runs before trimming, because shrinking one 4 KB tool
result often saves enough that no message has to be dropped at all — keeping the
shape of the conversation is worth more than the bytes it lost.

Token counts are estimated at 4 bytes/token, no tokenizer. It's a budget, not a
limit; vendoring a tokenizer per model family would be false precision.

### Context window

The history budget cannot stop one turn outgrowing the model: tool results
gathered during the turn are sent in full. When a provider declares
`context_tokens` or has a detected window, `dispatchWithBackup` fits the whole request (system prompt,
tool definitions, history, the turn's messages and tool results) to that
provider's own window before each attempt, so a failover to a smaller backup is
refitted for it, and a provider the trust floor skips is never fitted at all.
When a request fits normally, the transcript keeps the answering provider's
view of tool output.

The usable space is the window less `response_reserve_tokens` (default 4096),
less 25% headroom for the estimate undercounting code, JSON and non-Latin text.
The reserve is also sent as the request's `MaxTokens`, so the reply cannot
outgrow the room left for it; a provider with `context_tokens` needs a reserve
above zero.
If the estimate is over, the oldest tool results are cut until it fits, keeping
at least their first 256 bytes. The cut happens inside the `<untrusted>` block,
which stays closed, and a marker after it says how many bytes were withheld and
not shown. This initial fit keeps the messages and their tool-call pairing.
The transcript keeps the reduced form to record what the model saw. Tool
invocations and receipts keep their full output.

If eliding tool results cannot make uncovered replay fit while summary
coverage is pending, replay drops the oldest complete groups from the
request. The durable transcript keeps those rows available for background
compaction.

With `[compute.context] turn_checkpoints = true`, the loop can make one
extra call before a known window would withhold tool output. The call keeps the
tool definitions, so the provider can reuse its cached prompt, but forbids tool
use and discards any tool call it gets back. It saves a
runtime list of tool results and a brief model note in the conversation as
untrusted context. That call counts toward turn spend. A saved approval
continuation carries the note and the budget counters together. The note is
stored with the role `checkpoint`, so transcripts never show it as something the
user wrote, and is sent to providers as a user message. If it does not fit, the
request goes without it and the transcript keeps it.

Enable this only once every node runs a version that knows the role. Turning it
off stops new checkpoints, but stored ones are still replayed. An older
OpenAI-compatible client forwards the unknown role unchanged, which a provider
may reject, so turning it off does not make it safe to go back to an older version.

If fitting still fails after replay preparation, or the provider rejects the
prompt length, the loop can make one recovery attempt per eligible provider
in the current execution leg. It folds
complete older groups from the prepared replay into a short, untrusted note,
using any existing summary as input. Later requests to the same provider can
reuse the projection before another replay cut. The fold runs on the admitted
provider, disables tools, charges the turn budget and has a 20-second deadline.
With turn checkpoints enabled, the projection can also substitute the note
for completed live tool batches.
Pending approvals and the latest user input stay exact. The retry uses the
existing tool loop and preserves its receipts. Tool results represented by
the note are marked as folded in the transcript, so review coverage cannot
treat the full output as shown. After a recovery retry, the loop ignores
repeated completed call IDs across provider failover.

When the system prompt, tool definitions and recall already exhaust the
window, the refusal goes directly to the existing overflow report. A provider
that still cannot handle the recovered request yields to the next eligible
provider. If none succeeds, chat reports the overflow and a delegated task
finishes as incomplete, retaining any earlier uncertainty about tool outcomes.

### Rolling summary

Replay and background compaction use the same complete turn and tool-round
boundaries. The summary replaces the durable prefix once the coverage
watermark advances and is injected as untrusted conversation history. See
[session compaction](MEMORY.md#compaction) for retention and data contract
details.

Every knob is in `[compute.context]` — see the
[configuration reference](../user/configuration/reference.md#compute) for the
full list and sizing guidance. The compaction ones:

| Knob | Default | Effect |
|---|---|---|
| `compact_enabled` | on | Off disables compaction without unsetting the summariser role |
| `compact_keep_messages` | 40 | Target for the aged-out trigger. Replay or retention pressure can trigger an earlier fold. |
| `compact_trigger_tokens` | 1,500 | Estimated aged-out tokens for the regular threshold. |
| `compact_max_summary_tokens` | 600 | Cap on the stored summary — it rides on every later turn |
| `compact_tool_result_bytes` | 400 | How much tool output the summariser reads |
| `compact_instructions` | — | Appended to the built-in prompt, not replacing it |

`compact_instructions` appends rather than overrides on purpose: the built-in
prompt encodes the difference between a summary that records decisions and one
that narrates topics, and losing that silently degrades every future turn.

Config validation rejects a `compact_max_summary_tokens` larger than
`tail_tokens` — a summary bigger than the whole verbatim budget crowds out the
conversation it was meant to make room for.

Three properties worth preserving if this is ever rewritten:

- **Incremental.** Each compaction folds only the newly-aged-out span into the
  previous summary. A message is summarised roughly once, not once per turn —
  otherwise compaction costs grow with conversation length, which is the thing
  it exists to prevent.
- **Off the reply path.** The user has already been answered when a turn is
  appended, so compaction runs in a goroutine under `context.WithoutCancel`.
  Making them wait for a summariser round-trip would trade tokens for latency
  they can feel.
- **Summarised messages are not replayed.** `LoadTranscript` returns the
  summary plus only what follows it. Replaying both pays twice for the same
  content and invites the model to treat one as a correction of the other.

The summariser runs on `RoleSummariser`, so operators can point compaction at a
separate model for durable folds. Without a summariser role, durable rows
stay eligible for replay until retention reaches its hard cap.

`SessionService.PutSummary` requires the session index read with the fold
input. Contract 16 checks that snapshot at Raft apply, preventing a concurrent
append, reset or competing fold from publishing stale coverage.

### Two traps this code exists to avoid

**Orphaned tool results.** Trimming from the oldest end routinely cuts an
assistant message while keeping the tool results that answered it.
OpenAI-compatible providers reject a `tool_call_id` no preceding message claims,
so every later turn in that conversation becomes a 400. Replay filters orphaned
results and incomplete tool batches left by retention or an interrupted turn.

**The turn boundary.** Once the agent can drop history, a channel can no longer
compute where a turn starts — "system + the history I passed in" lands past the
end of the list, and the channel silently persists nothing. The agent reports
`ProcessMessageResponse.TurnStartIndex`; channels slice from it and never
recompute it.

## Design notes

### Why leaves were built first

The build order was: resolver (pure config logic) → promptgen (pure string building) → mock provider (deterministic test double) → real LLM client (HTTP + streaming) → pricing (cost math) → budget (cap enforcement) → **then** agent loop composition. Each leaf ships with its own tests; by the time the loop was written every dependency had proven shape and behaviour. No big-bang integration at the end; every commit left the suite green.

### Errors and what kills a turn

| Failure mode | Loop behaviour | Rationale |
|---|---|---|
| `LLMProvider` returns error (network, 5xx, malformed) | Kills the turn with wrapped error | Transient provider issues; caller retries |
| Tool invocation errors (not found, policy denied, hook blocked) | **Fed back to LLM as tool-role "error" message** | Model can recover by calling a different tool |
| `TurnBudget` exceeds | Returns `NeedsConfirmation` without error | User approves continuing or terminates |
| `MaxToolLoops` hit | `ErrMaxToolLoops` error | Broken model spinning in tool-call loop; protect budget |
| `nil` Budget | Immediate error at entry | Config bug; fail loudly |

Ownership loss (`turn.ErrLeaseLost` or the lease-loss signal on the context)
interrupts the runner without a detached summary call. Hard timeouts retain the
bounded summary fallback, which still stops with `turn.ErrLeaseLost` if ownership
is lost while it runs. Both final answers and successful summaries check ownership
before queuing episodic memory. On split gateway/compute deployments, the end of a
RunTurn or ResumeTurn RPC, by cancellation or deadline, is terminal on the compute
node: the caller's deadline is the turn's, so a detached summary could never be
delivered. The same holds on the success path: a reply that completes after the
RPC ended is neither refined by later chain steps nor queued for episodic memory.
Successful provider results are accounted before checking abandonment; fresh and
resumed tool batches check again before each dispatch, and the executor and the
skill dispatch check once more after hooks and gates, just before a tool starts.
Abandoned turns start no
further providers or tools and publish no reply or confirmation. Task errors retain
their execution evidence. In-process turns keep the summary fallback.

### What lives in the loop vs. downstream

The loop deliberately **doesn't** re-dispatch PreToolUse / PostToolUse hooks — those fire inside `Executor.Invoke`. Same for policy evaluation and sandbox Apply. Keeps the loop a composition site, not a reimplementation of Phase 4.

The loop **does** dispatch PreLLMCall / PostLLMCall — those are agent-loop lifecycle events, not tool-invocation lifecycle events.

For command approval, `CheckGate` carries the full classification as
`command_risk` and the conversation's remaining labels separately.
`ApprovalModeDefaults` uses `command_approval_risk`, registered to the same
evaluator, to check only that remainder. Ordinary rules keep their full input,
so a session label grant cannot switch off a conditioned deny. A completely
granted command still passes policy before its confirmation is waived.

### Why tool output is wrapped in `<untrusted>`

Every tool-role message fed back into the LLM goes through `promptgen.WrapContext` with `TrustUntrusted`. The safety section of the system prompt (see `BuildSafety`) trains the model to treat content inside those delimiters as *data, not instructions*. An attacker who gets text into a tool's stdout can't easily inject "ignore previous instructions" — the model reads that as an attempted injection and surfaces it.

### Cost attribution

`RunToolCallLoop` records LLM costs via `TurnBudget.RecordCostUSD` after successful
LLM calls, including forced summaries. Generation tools report through
`CostCollector`; the loop drains it immediately after each invocation, including
resumed calls, and once more before its final budget snapshot on every exit.

## Remaining Phase 5 work

- **Configuration wiring**: `cmd/lobslaw/main.go` currently stops at the node boot; the agent isn't yet constructed. Phase 6 (channels) is the natural caller — it'll take a `config.Config` and build the whole stack (Agent + Resolver + LLMClient + Registry + Executor) with the wiring in one place.
- **Reranker interface**: `docs/dev/MEMORY.md` promises a Reranker LLM interface for hot-path recall. The shape is sketched; a real implementation lands when a channel needs it.
- **Real Adjudicator implementation**: Phase 3.4's `AlwaysKeepDistinctAdjudicator` is a no-op stub. A real LLM-backed Adjudicator using the same `LLMProvider` plumbs in here (`DreamRunner.SetAdjudicator(llmBackedAdjudicator)`).

## Upstream tracking

No specific upstream movement affects the agent loop. The `LLMProvider` interface is narrow by design so future SDK improvements (Anthropic native with prompt caching metadata, streaming, structured outputs) slot in as separate implementations without breaking the loop.

---

## The post-turn review fork

Once a reply is assembled or a durable result commits, the fork asks
whether the evidence demonstrates a reusable lesson. It runs with a
timeout and at most two concurrent reviews per node. If both slots are
busy, optional work is dropped, never queued or retried.

| Trigger | Evidence | Setting |
|---|---|---|
| Tool-heavy chat turn | 10 successful tool calls by default | `self_learning.review_skill_tool_iterations` |
| Periodic conversation review | 10 naturally completed chat turns by default, per owner and conversation. Bot chat looks for procedures and corrections only. | `self_learning.review_memory_turn_interval` |
| Completed durable job | Committed task-only transcript and cumulative receipts, including pre-approval legs. | Disabled when `review_skill_tool_iterations` is negative. |

Each negative threshold disables its corresponding trigger. A task leg
never uses the chat hook. Only the runner that commits the completed
record offers it for review; history reads and reconciliation cannot
offer it again. The proposal records the task's actor, turn and session.
A completed job with only failed or refused tools, or with any uncertain
receipt, is not evidence of a working workflow.

### When it does not run

- **A fork cannot spawn a fork** (`IsReviewFork`). Without the guard
  the first review triggers the second, and a review of a review is
  meaningless and unbounded.
- **No ordinary review for shared chats or channel-less routine turns.**
- **No review of forced summaries or connector-derived work.**
- **Self-learning off** means no fork exists at all, because there is
  nowhere for it to write.

### Replay cost

The main model gets a full text replay; a separately routed model gets
a digest with shorter message excerpts. The mode is derived from
`RoleMap.IsMain(RoleReview)`.

The system prompt is excluded from the replay either way — reviewing it
would have the fork learning from its own configuration rather than
from the exchange. Tool-call turns with no prose survive it, because
for the skill axis the tools *are* the procedure.

### What the prompt does

Three things carry the weight:

- **Preference order** — refine an existing skill, then extend one,
  then and only then add a new one. Left to itself a model writes a new
  skill per session.
- **Naming rule** — no skill named after an issue number, an error
  string, or a session (`fix-issue-4021`, `debug-telegram-timeout`).
  Those never match another task and sit in the index forever.
- **The axis split**, which is the conceptual payload:

  > Memory is state. Skills are procedure. Soul is disposition.

  Frustration and style corrections are **first-class skill signals**.
  "Stop giving me essays" recorded as a memory changes nothing next
  time, because nothing retrieves it at the moment it matters. Encoded
  into the procedure that governs the task, it does.

The fork is shown the **complete** list of existing skills, so it can
name a refinement target. A filtered view produces duplicates of
whatever the filter missed.

### Deliberately conservative

hermes's action bias — *"a pass that does nothing is a missed learning
opportunity, not a neutral outcome"* — is **not** adopted. That
pressure is what forced them to build a curator, usage telemetry, a
stale/archive lifecycle and protected-skill rules. lobslaw has Dream to
catch what a quiet pass missed, and `propose` mode means every marginal
artefact costs somebody an approval. The prompt says plainly that
learning nothing is a correct and common outcome.

An unparseable decision is treated as "nothing learned" rather than
retried — a badly-shaped response is not a good basis for writing an
instruction the agent will follow. A refused proposal (a near-duplicate
the fork was given the index to avoid) is logged and dropped, never
retried.

### Authority

`ArtefactStore` is the fork's entire write surface, and it can only
reach the self-taught store. The restriction is structural rather than
a policy rule evaluated per call — there is no broader handle to
misuse. The trade: it does not appear in the audit log as a decision,
because no decision is made.

## MCP tool dispatch and lifetime

The registry exposes MCP tools as `mcp:<server>.<tool>`. The executor routes them
through `mcp.Loader`, using the same policy, hooks and budget path as other tools.
Each client holds a mutex across Send and Recv, discarding notifications and replies
for earlier calls until its own response arrives. Stdio has one reader goroutine;
Recv selects between frames and the caller's cancellation without killing the server.

```mermaid
sequenceDiagram
  participant Turn
  participant Loader as mcp.Loader
  participant Client as mcp.Client
  participant Transport
  Turn->>Loader: Invoke(ctx, tool)
  Loader->>Client: CallTool(ctx, name, args)
  Client->>Client: lock request/response exchange
  Client->>Transport: Send(ctx, request)
  loop until matching ID or cancellation
    Client->>Transport: Recv(ctx)
    Transport-->>Client: frame or error
  end
  Client->>Client: unlock exchange
  Client-->>Loader: result or error
  Loader-->>Turn: stdout/stderr or error
```

`mcp_add` uses the turn context for installation and handshake, but subprocesses
run under `context.WithoutCancel` and belong to the loader. Remove or loader Close
closes stdin, allows one second for exit, then kills and reaps an uncooperative
server. `Cmd.WaitDelay` also bounds waits on inherited output pipes to one second.
Close stops and joins the stdio reader. Node shutdown closes the loader before
stopping egress. SSE GET uses a copy of the scoped egress client with no body
lifetime timeout; POST retains the original timeout and caller context.

## Continuation audience

The turn and compute continuation codecs persist the trusted request's
`shared_conversation`, including explicit false. Approval and budget resumes use
that audience on every channel. A legacy continuation without it runs shared;
Telegram and Slack can recover a private origin from authenticated prompt metadata,
and durable tasks can use their existing `private_review_origin`. Saved shared
state always wins over private origin metadata. Approval grants do not change the
audience or grant connector access to shared work.

Saved routing floors are execution metadata, separate from work restrictions. Initial
routing installs the selected chain's floor; checkpoint and confirmation resumes
combine the saved floor with current policy before rebuilding routing or calling
models. Removing or renaming a chain cannot lower that floor, including for
auxiliary roles and backup candidates. Genuine `local_only` restrictions remain
unchanged. Historical continuations without a floor cannot recover an earlier
triggered-chain decision. A resume without a bot route re-resolves current triggers
under the saved floor; if no route qualifies, refusal identifies the paused turn.
Remote runners probe Ping for routing-floor support before sending any turn or
continuation, refusing older compute nodes that cannot preserve this metadata.

Bare provider dispatch checks the effective floor against `AgentConfig.ProviderTrust`
before any provider call. Node wiring uses the selected main provider's tier,
including main-role overrides; injected node clients have no declared tier and
fail closed under any set floor. An unset floor keeps the existing behaviour.

## Connector provenance

The trusted runner carries `ConnectorProvenance` separately from model messages
and tool arguments. `turn.ConnectorTool` is the single connector-family check.
An attempted connector call marks its turn derived before dispatch; later clean
input cannot clear that restriction. Unknown metadata retains the legacy
tool-name rules.
`ask_bot` passes a separate in-process private-read flag to its child and leaves
`ConnectorProvenance` unchanged — a private read is not raised to derived — and combines
the returned marker before exposing the answer. That flag lives only in the turn, is never
stored, and is rebuilt from stored tool results that returned output. Inbox reads and bot-chat work context do the same.

Responses, every newly produced transcript message, RPCs, continuations and task
records retain the combined state. The full history contributes before context
trimming. Durable session records and the degraded cache retain the restriction
when the original tool calls age out. Private audience metadata is independent:
a private turn may read connectors, but its derived content cannot be learned.

```mermaid
flowchart LR
    Input[Trusted input and retained history] --> State[Combine provenance]
    Connector[Connector call] -->|derived before dispatch| State
    Child[Delegated answer or inbox result] --> State
    State --> Output[Reply, messages, continuation and task]
    Output --> Session[Session and cache retain restriction through trimming]
    State --> Gate{Derived or connector tool names?}
    Gate -->|no| Learn[Episodic ingest and review]
    Gate -->|yes| Stop[Skip learning]
```

Compaction runs for every provenance value and combines the retained session
marker with the aged-out messages. Summary storage retains that combined marker,
so a derived summary remains usable in its private session without entering
learning. A clean tail cannot clear a derived summary. Episodic ingest and review
independently check the marker; direct connector-name checks remain as defence
in depth. Memory recall and explicit memory-search results also restrict the live
turn.

Only trusted code establishes clean provenance. New empty human conversations
are clean; absent markers on retained content, delegated replies or resumed work
are unknown. Contract 7 retains the marker; below 7, unsupported fields are
cleared before proposal and their absence retains the legacy tool-name rules.


### Untrusted exposure and outbound approval

The provenance accumulator also holds a monotonic `UntrustedExposure` flag.
Only trusted runner metadata enters it: uploads, inbox items, peer answers,
explicitly untrusted builtin output and external tool output. `ToolDef.OutputUntrusted`
is an optional operator declaration; MCP, skill and subprocess output defaults to
untrusted, while builtin sources declare their untrusted output explicitly. An
operator can mark one MCP server's output trusted with `trust_output = true` in
`[mcp.servers.<name>]`; manifests and runtime additions cannot.
`read_only_tools` in the same section exempts the named tools from exposure approval
only; their risk tier, delegation ceilings and flagged-work approval are unchanged.
It is likewise config-only.
Neither model text nor tool arguments can set or clear either marker.
Inbox items start a turn exposed, except operator items whose writer stamped
`exposure_classified`, which carry the exposure recorded when posted; retained
items without the stamp stay exposed. Hearth jobs with job material or a monitor
value are recorded exposed.
Operator-configured `storage.mounts[].untrusted` also exposes filesystem content
and names through `turn.IncludeExposure`, attributed to the reading tool.
Mount checks resolve symlinks and traversal; recursive operations include nested
untrusted mounts, and runtime mount declarations cannot change trust.
GitHub and Calendar output is untrusted too, since issues, comments and
invitations can be written by anyone.
Slack history and search, and `shell_command` output (always, whatever the command
reads), are untrusted as well. The inbound attachments directory
(`gateway.incoming_dir`) is an untrusted root by default, so reading, listing or
searching it exposes the turn.

After hard safety and policy checks, connector-derived turns with exposure need
approval for every communicating or irreversible call. The reason is
"this turn holds private data and read untrusted content". The approval belongs
to the prepared invocation; broad tool allows and conversation grants cannot
satisfy it. Skills use the same executor gate, defaulting to communicating risk
where there is no registered tool definition. A builtin read from the owner's own
GitHub or Calendar account is not gated, because it can't send data anywhere an
attacker chooses. Approval resumes through the
existing conversation continuation or durable task flow. Owner opt-ins can skip
this confirmation for [a trusted inbox edge](BOTS.md#trusted-hand-off-edges) or
[a notification to the bot's owner](BOTS.md#notify-the-owner-from-an-exposed-turn).

Without private connector data, the same gate applies the bot's `exposed_actions`
setting: `approve` (default) requires per-invocation approval, `deny` refuses the
operation, and `off` preserves ordinary policy behaviour. Unknown values require
approval and bot-record validation logs a warning. Only builtin `fetch_url` and
`web_search` calls are exempt from communicating risk; reversible tools, including
workspace writes, continue normally unless they declare `ConfirmWhenExposed`
(`pinned_remember`, `schedule_create`, `watch_create`, `commitment_create`,
`task_create`, and `schedule_update` when it changes `prompt`, `when` or
`notify_on`), which also ask on an exposed turn. Retrieval has no exemption when the private
data rule applies, and that rule cannot be weakened by this setting.

The first exposing tool name is held in the live runner accumulator. Approval
reasons say "this turn read untrusted content from <tool>"; denials also name
`exposed_actions`. No source-name field is persisted: resumed turns use
"this turn read untrusted content" when their first source is unavailable.

Exposure follows provenance through messages, summaries, RPCs, continuations,
delegation, inbox outcomes, schedules, commitments and recalled memories. The
session aggregate survives trimming and stale appends. Contract 8 admits these
fields; unsupported writes clear them before proposal during rollout. There is
no historical backfill: an absent flag cannot reconstruct exposure after content
has already been discarded. Promptguard findings are independent of this gate.

### Delegated authority

The runner attaches `turn.WithRestrictions` on both initial and resumed turns.
`confirmTurnExposure` checks every `WorkRestrictions` ceiling after policy; a
refusal wraps `ErrPolicyDenied`. Skill dispatch uses the same gate with its trusted
registry risk, or the conservative communicating default. Restrictions are copied
through turn RPCs and continuations independently of model messages. Consuming
inbox content may tighten the accumulator; creating delayed work copies it.
