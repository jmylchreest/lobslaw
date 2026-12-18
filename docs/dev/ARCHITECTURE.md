# lobslaw — Architecture

High-level shape of the system. Start here, then dive into a subsystem doc.

## Component diagram (C4 container level)

```mermaid
flowchart TB
  subgraph UserFacing["User-Facing (Phase 6)"]
    REST["gateway.Server<br/>/v1/messages /healthz /readyz<br/>/v1/prompts/{id} /v1/prompts/{id}/resolve"]
    TG["gateway.TelegramHandler<br/>webhook + inline keyboard"]
    Prompts["gateway.PromptRegistry<br/>confirmation state<br/>(in-memory, TTL auto-deny)"]
    JWT["pkg/auth.Validator<br/>HS256 (RS256/EdDSA=TBD)"]
    REST --> JWT
    REST --> Prompts
    TG --> Prompts
  end

  subgraph Agent["Agent loop (Phase 5)"]
    AgentLoop["compute.Agent<br/>RunToolCallLoop"]
    Resolver["compute.Resolver<br/>pick provider chain"]
    Promptgen["promptgen<br/>build system prompt"]
    Budget["compute.Budget<br/>turn spend/tools"]
    LLMClient["compute.LLMClient<br/>OpenAI-compat /chat/completions"]
  end

  subgraph Compute["Tool execution (Phase 4)"]
    Registry["compute.Registry<br/>tools + per-tool policy"]
    MCP["mcp.Loader<br/>server lifetime + serialised calls"]
    Executor["compute.Executor<br/>invoke pipeline"]
    Policy["policy.Engine<br/>rule walk + conditions"]
    Hooks["hooks.Dispatcher<br/>PreToolUse / PostToolUse / etc"]
    Sandbox["sandbox<br/>Apply → reexec helper"]
  end

  subgraph LLMLayer["LLM interpretation (Phase 5+)"]
    Summarizer["Summarizer iface<br/>(Dream consolidation)"]
    Adjudicator["Adjudicator iface<br/>(merge verdict)"]
  end

  subgraph Memory["Memory service (Phase 3)"]
    Store["memory.Store<br/>bbolt + Raft FSM"]
    MemSvc["memory.Service<br/>Store/Recall/Search/Forget/FindClusters"]
    Dream["memory.DreamRunner<br/>embedding retry + score + consolidate + merge phase"]
    Sessions["memory.SessionService<br/>durable conversation transcripts"]
    Raft["hashicorp/raft<br/>+ gRPC transport (pkg/rafttransport)"]
  end

  subgraph Cluster["Cluster core (Phase 1-2)"]
    Discovery["discovery.Service<br/>seed + DNS + UDP broadcast"]
    MTLS["pkg/mtls<br/>per-node certs"]
    NodeSvc["node.Node<br/>lifecycle + gRPC server"]
  end

  REST --> AgentLoop
  TG --> AgentLoop
  REST -- conversation history --> Sessions
  TG -- conversation history --> Sessions
  AgentLoop --> Promptgen
  AgentLoop --> Resolver
  AgentLoop --> LLMClient
  AgentLoop --> Executor
  AgentLoop --> Budget
  AgentLoop --> MemSvc

  Resolver -.reads config.toml.-> Resolver
  LLMClient --> Egress["egress.SmokescreenProvider<br/>one TCP / optional UDS listener"]
  RemoteSSH["remote_ssh / remote_scp"] -- remote/name --> Egress
  Egress -- other roles --> SharedProxy["shared smokescreen config<br/>deny resolved remote ranges"]
  Egress -- remote/name --> RemoteProxy["remote smokescreen config<br/>admit resolved remote ranges"]
  SharedProxy -- HTTPS --> ExternalLLM["External LLM<br/>(OpenAI, Anthropic, Ollama)"]
  RemoteProxy -- CONNECT --> RemoteHost["Configured remote host<br/>SSH"]

  Executor --> Registry
  Executor -- MCP dispatch --> MCP
  Executor --> Policy
  Executor --> Hooks
  Executor --> Sandbox
  Executor --> RemoteSSH

  Sandbox -. reexec .-> SandboxExec["lobslaw sandbox-exec<br/>(helper subcommand)"]
  SandboxExec -- prctl + landlock + seccomp --> Tool["target tool subprocess"]

  Dream --> MemSvc
  Dream --> Summarizer
  Dream --> Adjudicator

  MemSvc --> Store
  Sessions --> Store
  Store --> Raft

  NodeSvc --> MemSvc
  NodeSvc --> Executor
  NodeSvc -- owns and closes on shutdown --> MCP
  NodeSvc --> Policy
  NodeSvc --> Discovery
  NodeSvc --> MTLS

  Discovery -. peer list .-> NodeSvc
  MTLS -. creds .-> NodeSvc
  Raft -. consensus over mTLS gRPC .-> Raft
```

### Reading the diagram

- **Solid arrows** = runtime data/control flow.
- **Dashed arrows** = config read, reexec, inter-peer consensus — flows that don't fit the simple caller→callee model.
- **Boxes with a light-gray area** group components that ship together in a phase and share a natural API boundary.

### What's not shown

- **Per-request details** (request IDs, OpenTelemetry spans, logging) — cross-cutting, documented per subsystem.
- **Configuration flow** — `config.toml` is read once at boot; each component consumes its own section. It is watched for edits, but a reload applies only `[logging]` level and filters — every other changed section is reported as needing a restart rather than swapped underneath a running subsystem. The exception is a short list of tier 1 limits (`internal/settings`), which can be overridden live. An override is one sealed record in the `integration_settings` bucket, written as a compare-and-swap claim on its revision, so it replicates like any other Raft entry. Each node keeps an immutable effective snapshot (`config.toml` plus the stored overrides, stored values winning) that is rebuilt by an FSM hook when the record changes, and each turn reads it once when it starts. A write that reaches a follower is forwarded to the leader, which audits it first and refuses if the audit entry cannot be written, then saves and records the outcome.
- **Skills and plugins** (Phase 8): skills load from disk and Raft, the Executor dispatches them, and the model reads them through `skill_view`. The `lobslaw plugin` command installs and enables plugins, but a plugin's own `.mcp.json` is not read yet. See [SKILLS.md](SKILLS.md).

---

## Deployment topology

```mermaid
flowchart LR
  subgraph SingleNode["Single-node (personal use)"]
    N1["lobslaw<br/>all functions enabled"]
  end

  subgraph MultiNode["Multi-node cluster"]
    N2["node A<br/>memory + storage"]
    N3["node B<br/>memory + storage + compute + gateway"]
    N4["node C<br/>memory + storage"]
    N2 <-- Raft/mTLS --> N3
    N3 <-- Raft/mTLS --> N4
    N2 <-- Raft/mTLS --> N4
  end
```

Two roles, spelled with three function names: `memory` and `storage` (raft-backed state, mutually required — naming either yields both) and `compute` (the agent). The Raft quorum is the subset of nodes running state.

`policy` and `gateway` were separate functions and are both deprecated. `policy` never selected anything of its own — the policy and memory services are gated on hosting raft, which memory already implies, and rule enforcement is wired from the store. `gateway` was a second switch for one decision: the gateway cannot run without an agent, and `[gateway].enabled` already decides whether it listens. Both are accepted in config and normalised away with a warning. See R25.

Extra state nodes are Raft replicas for durability, not a memory service other nodes consume: memory is always local, and `MemoryServiceClient` is generated but uncalled. That is a decision (2026-08-16), not an omission — revisit only if remote memory is ever designed.

---

## Original implementation phases

| Phase | Components shipped | See |
|---|---|---|
| 1 | Foundation (config, logging, mTLS, crypto, types) | — |
| 2 | Cluster core (node.Node, Raft, discovery, gRPC) | [DISCOVERY.md](DISCOVERY.md) |
| 3 | Memory service (Store/Recall/Search/Forget, Dream, consolidation merge) | [MEMORY.md](MEMORY.md) |
| 4 | Tool execution (Registry, Policy, Hooks, Executor, Sandbox) | [SANDBOX.md](SANDBOX.md) |
| 5 | Agent Core + Provider Resolver + promptgen + LLM client + budget | [AGENT.md](AGENT.md) |
| 6 | REST + Telegram channels + confirmation prompts + JWT (HS256 + JWKS RS256/EdDSA) | [GATEWAY.md](GATEWAY.md) |
| 7 | Scheduler + PlanService + CAS-claim cluster coordination + built-in agent:turn handler | [SCHEDULER.md](SCHEDULER.md) |
| 9 | Storage (Manager + Watcher + local/nfs/rclone backends + StorageService gRPC) | [STORAGE.md](STORAGE.md) |
| 8 | Skills (manifest parsing, registry, python/bash invoker, sandbox integration, agent dispatch, plugin CLI, MCP client, ed25519 signing, RTK hooks) | [SKILLS.md](SKILLS.md) |
| 10 | SOUL (loader, dynamic adjustment with LLM/regex classifier + cooldown + persist, lingua-go language detection, min-trust-tier validation) | internal/soul |
| 11+ | Audit, Polish | [Archived plan](../archive/PLAN.md) |

---

## Inter-subsystem flows

The diagrams below are **retroactively added** per aide decision `lobslaw-documentation-diagrams` to bring shipped components into compliance. New flows land with their diagrams from day one.

### Tool invocation pipeline (Phase 4)

Agent loop → Executor → Registry → denial checks → PreToolUse rewrite → effective-input safety and approval gates → Sandbox → subprocess → PostToolUse hook.

```mermaid
sequenceDiagram
  autonumber
  participant Agent as compute.Agent (Phase 5)
  participant Exec as compute.Executor
  participant Reg as compute.Registry
  participant Pol as policy.Engine
  participant Hook as hooks.Dispatcher
  participant SB as sandbox.Apply
  participant Tool as target subprocess

  Agent->>Exec: Invoke(InvokeRequest{tool, params, claims})
  Exec->>Reg: Get(tool)
  Reg-->>Exec: ToolDef
  Exec->>Exec: hardlineCheck(params)
  Note over Exec: compiled-in floor, evaluated BEFORE policy<br/>so no configuration can reach past it
  Exec->>Pol: Reject tool-policy denials before hooks
  Exec->>Hook: PreToolUse (fresh calls only)
  Hook-->>Exec: effective input or block/error
  Exec->>Exec: hardlineCheck(effective input)
  Exec->>Pol: Evaluate(claims, "tool:exec", tool)
  alt decision = deny / require_confirmation
    Pol-->>Exec: deny / require_confirmation
    Exec-->>Agent: error (ErrPolicyDenied / ErrRequireConfirm)
  else allow
    Pol-->>Exec: allow
    Exec->>Pol: Evaluate(claims, gate action, per-call resource)
    Note over Exec,Pol: per-tool gate, own action so the<br/>tool:exec allow cannot satisfy it
    alt gate asks
      Pol-->>Exec: require_confirmation
      Exec-->>Agent: ConfirmationRequest{action, resource, summary}
    end
    Exec->>Exec: sensitive-path confirmation
    opt gates approved
      Exec->>Exec: resolveToolPath (EvalSymlinks, root-contain)
      Exec->>Exec: resolvePolicy(tool) → tool-spec → fleet → nil
      Exec->>SB: Apply(cmd, policy)
      Note over SB: may rewrite cmd<br/>to /proc/self/exe sandbox-exec<br/>if Policy has enforcement
      Exec->>Tool: exec (capped stdout/stderr, env whitelist)
      Tool-->>Exec: exit + output
      Exec->>Hook: PostToolUse(payload)
      Exec-->>Agent: InvokeResult
    end
  end
```

### Sandbox enforcement via reexec helper (Phase 4.5.5)

```mermaid
sequenceDiagram
  autonumber
  participant Parent as lobslaw (agent)
  participant Fork as fork'd child
  participant Helper as sandbox-exec<br/>(same binary, hidden subcmd)
  participant Kernel as Linux kernel
  participant Target as target tool

  Parent->>Parent: sandbox.Apply rewrites cmd<br/>cmd.Path = /proc/self/exe<br/>argv = ["lobslaw", "sandbox-exec", "--", "/real/tool", "args..."]<br/>env += LOBSLAW_SANDBOX_POLICY=<b64>
  Parent->>Fork: clone(Cloneflags: CLONE_NEWUSER|NEWNS|NEWPID|...)
  Note over Fork,Kernel: UID/GID mappings written<br/>by parent before child resumes
  Fork->>Helper: execve(/proc/self/exe sandbox-exec ...)
  Helper->>Helper: Decode policy from env,<br/>unset LOBSLAW_SANDBOX_POLICY
  Helper->>Kernel: prctl(PR_SET_NO_NEW_PRIVS, 1)
  Helper->>Kernel: landlock_create_ruleset + add_rule + restrict_self
  Helper->>Kernel: seccomp(SET_MODE_FILTER, TSYNC, &bpf)
  Helper->>Target: execve(/real/tool, args, env)
  Note over Target: Tool runs with all<br/>kernel enforcement active
```

See [SANDBOX.md](SANDBOX.md) for the library choices (go-landlock, elastic/go-seccomp-bpf), the rationale for the reexec pattern over alternatives, and the upstream Go proposal that may collapse this into stdlib.

### Memory dream cycle with merge phase (Phase 3.3 + 3.4)

```mermaid
sequenceDiagram
  autonumber
  participant Scheduler
  participant Dream as memory.DreamRunner
  participant Store as memory.Store
  participant Sum as Summarizer iface<br/>(Phase 5 LLM)
  participant Adj as Adjudicator iface<br/>(Phase 5 LLM; default stub)
  participant Embed as Embedder
  participant Raft

  Scheduler->>Dream: Run(ctx)
  Note over Dream: Skip if not Raft leader
  opt Active data contract 3
  Note over Raft: Activation atomically backfills missing vectors and records marker
  Dream->>Raft: Apply(one-shot backfill if historical contract-3 marker absent)
  Dream->>Store: Read eligible embed_outbox entries
  loop pending entry, bounded per pass
    Dream->>Embed: Embed(source text), unless breaker open
    alt success and source unchanged
      Dream->>Raft: Apply(vector PUT + outbox DELETE atomically)
    else provider failure
      Dream->>Raft: Apply(attempt + retry time; failed at limit)
      Note over Dream: Open breaker and stop drain; failed entries remain visible
    end
  end
  end
  Dream->>Store: ForEach(episodic)
  Store-->>Dream: candidates
  Dream->>Dream: score (recency × importance)
  Dream->>Dream: selectTopN

  alt Summarizer wired (Phase 5+)
    Dream->>Sum: Summarize(candidates)
    Sum-->>Dream: summary + embedding
    Dream->>Raft: Apply(Put consolidated VectorRecord)
  end

  Dream->>Store: prune (score < threshold, non-long-term)
  Dream->>Raft: Apply(Delete low-score episodics + their outbox entries at contract 3)

  Note over Dream: Phase 2 — merge flow
  Dream->>Store: FindClusters(retention=long-term)
  Store-->>Dream: []Cluster

  loop each cluster
    Dream->>Adj: AdjudicateMerge(cluster)
    Adj-->>Dream: MergeDecision{verdict, text, reason}

    alt verdict = Merge
      Dream->>Raft: Apply(Put consolidated from MergedText)
      Dream->>Raft: Apply(Delete each source id)
    else verdict = Conflict
      Dream->>Raft: Apply(Put each record with metadata[conflict-cluster]=id)
    else verdict = Supersedes
      Dream->>Raft: Apply(Put each record with metadata[supersedes-chain]=id)
    else verdict = KeepDistinct (default / LLM error)
      Note over Dream: no action — conservative
    end
  end

  Dream->>Raft: Apply(Put dream-session episodic record)
  Dream-->>Scheduler: DreamResult{Consolidated, Pruned, Merge{...}}
```

### Forget cascade (Phase 3.2)

```mermaid
sequenceDiagram
  autonumber
  participant Caller
  participant Svc as memory.Service
  participant Scan as forgetScan
  participant Casc as forgetCascade
  participant Raft

  Caller->>Svc: Forget(ForgetRequest{query/tags/before/ids})
  Svc->>Svc: validate at-least-one-filter
  Svc->>Svc: check leader
  alt explicit ids provided
    Svc->>Svc: seed matched from ids
  end
  alt query/tags/before provided
    Svc->>Scan: scan(store, query, before, tags)
    Note over Scan: match sources and consolidations, including vectors<br/>even when Dream has deleted the originals
    Scan-->>Svc: matched record IDs
  end
  Svc->>Casc: cascade(store, matched)
  Note over Casc: any consolidated record whose SourceIDs<br/>intersect matched → included<br/>(aggressive sweep — see lobslaw-forget-cascade)
  Casc-->>Svc: swept IDs
  loop matched ∪ swept
    Svc->>Raft: Apply(Delete vector)
    Svc->>Raft: Apply(Delete episodic; at contract 3 also delete its outbox entry atomically)
  end
  Svc-->>Caller: ForgetResponse{records_removed, consolidations_reforged}
```

### Policy evaluation (Phase 4.2)

```mermaid
sequenceDiagram
  autonumber
  participant Caller as Executor / RPC
  participant Eng as policy.Engine
  participant Store as memory.Store (rules)
  participant Eval as ConditionEvaluator

  Caller->>Eng: Evaluate(ctx, claims, action, resource)
  alt claims nil
    Eng-->>Caller: Decision{Deny, "no claims"}
  end
  Eng->>Store: load rules (descending priority)
  Store-->>Eng: rules
  loop each rule in priority order
    Eng->>Eng: subject match? action glob? resource glob? scope?
    alt skip
      Note over Eng: continue
    else match
      Eng->>Eval: conditionsHold(ctx, conditions) [RLock]
      alt evaluator errors, rule is allow
        Note over Eng: skip — can only be<br/>more restrictive than applying
      else evaluator errors, rule is deny / require_confirmation
        Eng-->>Caller: Decision{rule.Effect, "applied without evaluating"}
      else conditions true
        Eng-->>Caller: Decision{rule.Effect, reason}
      else conditions false
        Note over Eng: skip — definitely does not apply
      end
    end
  end
  Note over Eng: no rule matched →<br/>Decision{Deny, "default deny"}
  Eng-->>Caller: Decision
```

### Channel request flow (Phase 6)

Inbound user message → channel → agent → back. Confirmations branch through the shared `Prompts` registry — raft-backed where the node hosts cluster state, so a confirmation can be answered on a node that did not ask it.

```mermaid
sequenceDiagram
  autonumber
  participant Client
  participant CH as Channel<br/>(REST Server or<br/>TelegramHandler)
  participant Auth as pkg/auth.Validator<br/>(REST only)
  participant Agent as compute.Agent
  participant Reg as gateway.PromptRegistry

  Client->>CH: POST /v1/messages<br/>or Telegram webhook
  alt REST with validator
    CH->>Auth: Validate(bearer)
    Auth-->>CH: *types.Claims or error
  else Telegram
    CH->>CH: webhook-secret constant-time compare<br/>+ firstSeen(update_id) dedup<br/>+ resolveScope(user)
  end
  CH->>Agent: RunToolCallLoop(req)
  Agent-->>CH: ProcessMessageResponse

  alt resp.NeedsConfirmation
    CH->>Reg: Create(turnID, reason, channel, TTL)
    Reg-->>CH: Prompt{ID}
    alt REST
      CH-->>Client: 200 {prompt_id, needs_confirmation}
      Note over Client,Reg: client polls GET /v1/prompts/<id><br/>then POST /v1/prompts/<id>/resolve
    else Telegram
      CH->>Client: sendMessage + inline_keyboard<br/>callback_data "prompt:<verb>:<id>"
      Note over Client,Reg: user tap → callback_query webhook →<br/>handleCallbackQuery → Resolve
    end
  else plain reply
    CH-->>Client: 200 (JSON) or sendMessage (TG)
  end
```

See [GATEWAY.md](GATEWAY.md) for route tables, auth modes, dedup behaviour, and the PromptRegistry's atomic-resolve contract.

### Node startup and cluster join (Phase 2)

```mermaid
sequenceDiagram
  autonumber
  participant Op as Operator
  participant Node as node.Node
  participant MTLS as pkg/mtls
  participant Disc as discovery.Service
  participant Seed as Seed peer
  participant Raft

  Op->>Node: New(cfg) + Start(ctx)
  Node->>MTLS: LoadNodeCreds(ca, cert, key)
  MTLS-->>Node: NodeCreds
  Node->>Node: grpc.NewServer with mTLS
  Node->>Raft: NewRaft(transport using mTLS)
  Node->>Disc: start (seed + DNS + UDP broadcast)

  par Seed dial
    Disc->>Seed: dial over mTLS
    Seed-->>Disc: NodeInfo list
  and UDP broadcast (optional)
    Disc->>Disc: send announce
    Disc-->>Disc: receive announces from L2 peers
  end

  alt initial bootstrap
    Node->>Raft: Bootstrap(self-only)
  else join existing
    Node->>Seed: NodeService.AddMember(me)
    Seed->>Raft: AddVoter
    Raft-->>Seed: committed
    Seed-->>Node: ok; Raft streams replicate
  end

  Node-->>Op: Serving (SIGTERM → graceful Shutdown)
```

---

## Diagram maintenance

Per aide decision `lobslaw-documentation-diagrams`:

1. These diagrams MUST stay accurate. A PR that changes an underlying flow without updating its diagram is incomplete.
2. New flows ship with diagrams from day one.
3. Co-located with prose. Each subsystem doc owns its sequence diagrams; the architectural overview lives here.

The diagrams above are **retro-fitted** to bring Phases 1–4 into compliance. Any drift you spot → patch in the same commit as whatever caused it.
