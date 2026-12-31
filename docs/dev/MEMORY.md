# Memory

How `internal/memory` provides persistent, semantically-searchable, self-rationalising memory for the agent.

## TL;DR

Buckets persisted through Raft:

- **VectorRecords** — dense embeddings + text. Semantic recall.
- **EpisodicRecords** — structured events with tags, importance, timestamps. Dream/REM consolidation source.
- **EmbedOutbox** — pending and failed embeddings, keyed by episodic record ID; active data contract 3 only.
- **Sessions / SessionMessages** — durable conversation transcripts. See [Sessions](#sessions) below.

Every operation distinguishes **deterministic primitives** (cheap math — Search, FindClusters, Forget) from **LLM interpretation**. Summarizer and Adjudicator are built. The Reranker is not — see the note under it. Callers compose the two layers into workflows. The memory service never calls an LLM directly; the LLM layer never writes to the store directly. Hard boundary.

## Architectural split

```
┌─ Memory service (deterministic) ─┐      ┌─ LLM layer (interpretive) ─┐
│  Store    Recall                  │      │  Summarizer                 │
│  Search   FindClusters            │      │  Adjudicator                │
│  Forget   EpisodicAdd   Dream     │      │  Adjudicator                │
│                                   │      │  (Reranker: design only)    │
└───────────┬──────────────────────┘      └────────────┬────────────────┘
            │                                          │
            └──────────── Caller orchestration ────────┘
              Agent loop / DreamRunner / Channel handlers
```

**Why the split**: cost opacity, testability, injectability. A caller that only needs cheap candidate retrieval shouldn't pay for an LLM call. Tests exercising merge-flow plumbing shouldn't need an LLM mock. Different callers may inject different LLM strategies. Only the Summarizer side is populated today — the split is what let the other two be removed without touching a memory primitive.

See aide decision `lobslaw-memory-merge-architecture` for the full rationale.

---

## Deterministic primitives

### Store / Recall / EpisodicAdd

Persist VectorRecords and EpisodicRecords via Raft (`raft.Apply`). Recall reads by ID from the local store directly — no Raft round-trip for reads. See `internal/memory/service.go`.

**Creating an episodic memory goes through `memory.Remember`, and only
through it** (`internal/memory/remember.go`). It stamps owner,
visibility and session from the turn when the caller has not set them,
refuses a record nobody would be able to read, and writes the paired
VectorRecord that makes the memory findable by meaning.

There used to be three ways in — conversation ingest, `EpisodicAdd`,
and the `memory_*` tools — and only ingest was complete. The other two
each assembled a record by hand, and each missed the same two things:
ownership, without which the record is visible only to `Everyone()`,
and the vector, without which nothing finds it except lexical fallback.
Three callers assembling a record from parts is what made the same pair
of mistakes twice; `EpisodicAdd` now delegates rather than applying its
own entry, which is why it can refuse an ownerless record where it
previously stored one and reported success.

### Embedding outbox

The outbox is dormant until the replicated active contract reaches 3. Below 3,
no bucket or backfill marker is created, episodic writes queue nothing, Remember
uses the plain best-effort vector PUT (warning on failure), and Dream skips the
outbox. New outbox commands are refused before proposal, including forwarded raw
commands, and checked again on every replica. Archive writes use the same active
contract. See [ROLLING_UPGRADES.md](ROLLING_UPGRADES.md) for the supported binary pairs.

At active data contract 3, each new episodic PUT also writes an encrypted
`embed_outbox` entry in the same Raft apply and bbolt transaction. A successful
vector PUT removes entries named by its `SourceIds` in that transaction. Remember still tries
embedding immediately; an unavailable provider, empty vector or failed
vector write leaves durable work for Dream instead of a silent recall gap.
Archive imports use the same transaction hooks.

Contract-3 activation performs a one-shot backfill inside its Raft transaction.
Before scoring, leader-gated Dream can also finish that backfill through Raft
for an already-contract-3 historical directory. The FSM scans vectors' `SourceIds`
and enqueues every episodic record without a non-empty embedding, preserving
existing attempts and failed
entries. The scan and its encrypted completion marker commit together;
subsequent passes and restarts do not repeat it.

Dream drains up to 100 eligible entries per pass using the configured
embedder, independently of the summariser or adjudicator. Success preserves
the source's owner, visibility, session, retention, timestamp and provenance,
and commits the vector and outbox deletion in one Raft apply. The FSM checks
the source record and attempt count before completing a retry, so a forgotten
or changed source cannot be indexed by stale work. Only a new episodic
record is queued; rewriting an existing one (a visibility change or a rebind)
does not queue it again, so it is never given a second vector.

One provider failure stops the drain and opens a simple in-runner breaker:
one hour initially, so the next nightly pass still retries, doubling on consecutive failures up to seven days.
The entry's next eligible time is also persisted. Success resets the breaker.
After five failed drain attempts an entry is marked `failed`, remains in the
bucket and is no longer retried. No configured embedder leaves entries pending
without consuming attempts. These bounds live in `internal/memory/constants.go`.

`debug_memory` reports `embed_outbox_depth` (including failed entries) and
`embed_outbox_failed`; a count failure reports -1 and logs a warning. Physical
FSM snapshots contain the entire database, including this bucket and the
backfill marker. Episodic deletion removes the matching outbox entry in the
same transaction, including Forget, retention pruning, offline purge and
archive replacement. Explicit source deletion therefore also removes failed work.

### Search — vector cosine similarity

Takes a query embedding, scans the vector bucket, returns top-K by cosine similarity. **Callers then weight that score by recency** before ranking (`memory.RecencyWeight`, see [Ranking](#ranking)): a 90-day half-life with a floor, so a record keeps at least half its similarity score however old it is, and long-term records do not decay at all. Recency tilts the ordering; it never overrules relevance, because a fact stated once and still true has to stay recallable. Ranking was pure cosine until 2026-08, so a three-year-old fact and a three-minute-old one competed on wording alone. Scope/retention filters apply during the scan (records failing a filter are never scored). O(N × D) where D is embedding dimension. Personal-scale-acceptable; HNSW upgrade tracked in DEFERRED.md.

**No text-based search.** `SearchRequest.Text` returns `Unimplemented` — the caller computes the embedding via the provider resolver, then calls Search with that embedding. When embedding fails, recall falls back to a lexical scan rather than returning nothing.

### FindClusters — pairwise cosine + union-find

Discovers groups of near-duplicate records without an input query.

```go
clusters, _ := mem.FindClusters(ctx, &FindClustersRequest{
    Threshold:       0.88,          // cosine floor
    MinClusterSize:  2,             // skip singletons
    MaxClusterSize:  10,            // split hairballs
    RetentionFilter: "long-term",   // session records never merge
    ScopeFilter:     "alice",
})
```

- Pure math; no LLM dependency.
- Filter applied during the scan — mixed-retention records never cross-cluster.
- Consolidated records (`SourceIds` non-empty) are skipped — we cluster sources, not summaries.
- Dense components exceeding `MaxClusterSize` are split by nearest-first greedy chunking, preserving the tightest neighbour pairs.
- `Cluster.Id` is a stable SHA-256 of sorted member IDs — lets audit logs correlate re-observations across Dream runs.
- `MinSimilarity` / `AvgSimilarity` populated from intra-cluster edges only.
- Output sorted by descending average similarity.

### Forget — full-text, tag, timestamp, or explicit IDs

```go
// Topic-based forget:
mem.Forget(ctx, &ForgetRequest{Query: "medical", Tags: []string{"health"}})

// Explicit IDs — how Search → preview → Forget composes:
hits := mem.Search(ctx, &SearchRequest{Embedding: q, Limit: 50})
// ... client-side preview / confirmation ...
mem.Forget(ctx, &ForgetRequest{Ids: idsOf(hits.Hits)})
```

Deletion cascades via `SourceIds` — any consolidated record whose sources intersect the matched set is also deleted. See aide decision `lobslaw-forget-cascade` for the "aggressive sweep" rationale (forgetting a source while keeping the summary would leak the forgotten content via the summary's embedding).

The initial scan matches both source and consolidated episodic records and vectors.
A Dream merge can therefore be forgotten by its summary text after Dream has
deleted the originals. Its paired vector and records derived from it are swept
through the same cascade; episodic deletion also removes any embedding-outbox
entry at data contract 3 in the same Raft transaction.

At least one of `query`/`before`/`tags`/`ids` must be set — the handler refuses "forget everything".

---

## LLM interpretation interfaces

All defined in `internal/memory/` but have no memory-service dependencies. Each takes context + data, returns a decision. Summarizer is the only one implemented; the other two are described here as design.

### Summarizer

```go
type Summarizer interface {
    Summarize(ctx, events []string) (summary string, embedding []float32, err error)
}
```

Consolidates a batch of episodic records into a narrative. Called during Dream's consolidation phase. `nil` makes Dream skip summarisation.

### Adjudicator

```go
type Adjudicator interface {
    AdjudicateMerge(ctx context.Context, cluster *lobslawv1.Cluster) (*Adjudication, error)
}
```

Decides what a cluster of near-identical memories MEANS: the same
fact twice (`merge`), the same subject at different times
(`supersedes`), two things that cannot both be true (`conflict`), or
similar wording about different things (`keep_distinct`).

`internal/compute.DreamAdjudicator` is the implementation, on the same
provider Dream summarises with. **A nil Adjudicator makes the phase
absent, not inert** — clustering does not run either. The previous
version installed an always-keep-distinct stub at construction, so an
O(n²) similarity pass ran nightly to reach a conclusion it already
had; a stub that satisfies an interface is not the same as a feature.

The prompt is biased toward `keep_distinct` and says so twice. The
costs are not symmetric: a duplicate left alone costs a little recall
budget, and a wrong merge loses a memory.

### Reranker (design; not implemented)

The `RoleReranker` constant, its provider selection, the
`[compute.roles] reranker` config field and the `list_providers` line
advertising it were removed. No reranking code ever existed — an
operator could configure a provider for the role, the node would hold a
client for it, and nothing would call it.

It was removed rather than built on economics: passive recall runs on
every turn with no tool call in front of it, so a rerank there is an
extra model call per turn to reorder a handful of candidates down to
three. Reranking earns its keep when fifty candidates must become five
for something expensive downstream. If it is wanted later,
`memory_search` is the place — the model asked by name, so a second
call is proportionate.

The shape below is retained as the intended design, not a description
of code that exists.

```go
// Shape proposed; not implemented.
type Reranker interface {
    Rerank(ctx, query string, candidates []*VectorRecord, topN int) ([]RerankResult, error)
}
```

The second stage of two-stage RAG. Vector `Search` is high-recall/cheap (cosine can't reason about intent, negation, temporal qualifiers); LLM rerank over top-K candidates is high-precision. Not scheduled — see above for why the per-turn cost does not pay here.

---

## Flow diagrams

Full sequence diagrams for the Dream cycle and the Forget cascade live in [ARCHITECTURE.md](ARCHITECTURE.md) since they span component boundaries. The composition workflows below describe the same flows in caller-side code.

## Composition workflows

### Hot-path recall

What actually runs, in `ContextEngine.Assemble`:

```go
hits          := vectorRecall(audience, queryEmbedding)  // or lexicalRecall on any embedding failure; floor + quarantine applied here
scored        := hits × EpisodicRecency(record)          // 90-day half-life, floored at 0.5; long-term exempt
ranked        := Diversify(sortByScore(scored))          // MMR over MaxRecall × 2 candidates
blocks        := take(ranked, MaxRecall, MaxRecallTokens) // count AND size; tighter wins
systemPrompt  := promptgen.WrapContext(blocks)           // <untrusted>, per block
```

Both paths collect `MaxRecall × 2` candidates and rank them before the count is cut (#469).

No LLM rerank stage — see Reranker above. Both bounds are applied at
assembly rather than by the retrieval strategies, so neither depends on
a strategy having remembered to enforce it.

Passive recall does **not** fuse in the lexical list. That would add a
full episodic scan to every turn, and R20e's rule stands: a semantic
search that found neighbours and floored all of them has answered the
question. Lexical recall remains the fallback for an unsearchable corpus.

Lexical matching (`memory.TokeniseQuery`, `memory.IndexAtWordStart`) is
shared by passive recall, `memory_search` and transcript search. It
matches word prefixes in spaced scripts (`run` finds `running`, but `hey`
cannot find `they`). A match beginning with, or immediately following,
Han, Hiragana, Katakana, Hangul or Thai accepts substrings instead.
`TokeniseQuery` splits runs of those scripts into overlapping character
bigrams, retaining a single-character run and separating adjacent Latin
text. This lets a query such as `東京在哪` recall `我住在東京` without
requiring the whole query verbatim. Passive recall still requires at
least two scoring terms; an explicit substring search can use a single
term such as `東京`.

### Ranking

Three stages run over result lists a search already produced. None reads
a posting list, decrypts another record or fetches another vector
(`internal/memory/rank.go`).

```mermaid
flowchart TD
    Q[query] --> S["semantic list: embed, VectorSearch, episodic dereference<br/>(audience re-checked, tag filter)"]
    Q --> L["lexical list: LexicalSearch<br/>(word-start terms, audience, tag filter)"]
    S --> DS["× EpisodicRecency on cosine, re-sort"]
    L --> DL["× EpisodicRecency on share of terms, re-sort"]
    DS --> F["FuseRanks: Σ 1/(60 + rank)"]
    DL --> F
    F --> M["Diversify: near-duplicates (cos ≥ 0.92) go last"]
    M --> R["memory_search result<br/>strategy = rrf(semantic+tokenised-substring)"]
    V["passive recall: vector hits<br/>floor + quarantine + audience"] --> D2["× EpisodicRecency"] --> M2["Diversify: MMR, λ = 0.7,<br/>plus near-duplicate demotion"] --> B["MaxRecall cut, disputes, token budget"]
    T["transcript search: per message,<br/>share of terms matched, scheduler turns × 0.25"] --> TS["best + capped volume bonus,<br/>× RecencyWeight(updated_at)"] --> TB["best-N snippets per session"]
```

**Fusion.** `memory_search` runs both strategies concurrently on every
query, each to twice the requested limit, and merges them by reciprocal
rank, `k = 60`. Ranks need no shared scale, so cosine and match counts
combine without calibration. `strategy` reports what contributed:
`rrf(semantic+tokenised-substring)`, `semantic` or `tokenised-substring`.
When the query cannot be embedded or the vector search fails, the result
is the lexical list already scanned, reported as `substring_fallback`
with `embedding_failed`. A result's `score` remains its cosine, when it
has one. With zero hits, `strategy` is `none`, including when embedding failed.

**Decay.** One function, `memory.RecencyWeight`, serves recall,
`memory_search` and transcript search. `EpisodicRecency` exempts
`RETENTION_LONG_TERM`, so the evergreen set is whatever Retention says
rather than a list somebody maintains. On `memory_search` it weights
each strategy's own score (cosine, or share of query terms matched)
before fusion. Adjacent fused ranks differ by under 2%, far less than
the multiplier's range, so decaying the fused score would let age
overrule relevance. Decayed per list, each hit is ranked by score ×
recency, and recency never costs more than half. An older match keeps
its place over fresher ones that score less than its decayed score: a
120-day-old full match (≈0.70) stays above fresh half matches (0.5).
Recency settles equal scores.

**Diversity.** `Diversify` uses only vectors the search already decoded,
and a hit without one is never treated as similar. A candidate at
Dream's near-duplicate bar (`mergeMinSimilarity`, 0.92) is placed behind
every candidate that is not one, so top-K holds two views of one memory
only when nothing else qualifies. Passive recall also applies MMR's
graded novelty (λ = 0.7), since every candidate there has a vector.
`memory_search` does not: lexical-only hits have no vector, so graded
similarity would only ever penalise the semantic ones.
Near-duplicate demotion also requires a vector, so lexical-only recall
can still surface near-identical records.

**Filters come first.** Audience, tag, quarantine and the R20e floor
are applied by the strategies before ranking. Every stage only reorders
what they admitted, so no stage can bring a filtered record back.
Recall annotates disputes after the `MaxRecall` cut, so it reads only
records that can be rendered.

Both scans decode only the fields they read, into reused buffers, and
take bbolt's key bytes (`Store.ForEachBytes`), copying a key only for a
record that enters the bounded top-K. Full records are loaded for those
survivors only, with two spares on the lexical side for a record the
scan accepts and the full decode rejects. The lexical scan's allocation
therefore tracks matching records, not the corpus: about 1,200 allocations
at 10,000 records with one in ten matching. The vector scan still converts
owner, scope and session ref to strings for every record, about 2.4
allocations per record.

**A disputed hit travels with the memory it disagrees with**, in one
block, marked `disputed=<verdict>` on the Source attribute. One block
because the budget could otherwise take one side and drop the other,
which is how a contradiction becomes a confident wrong answer. The
counterpart is re-checked against the audience: a verdict can name a
record this caller may not read, and rendering it would leak that
record through the back door of an argument about it.

Recall travels in the same `user` message as the turn text, with the
`<untrusted>` wrapper as the only boundary. Two adjacent user messages
would let a provider that merges same-role turns erase a separation the
wrapper is supposed to own.

### Consolidation log

Dream merges, supersedes and prunes memories on its own schedule. The
verdict and the reason were computed on every run and then written to a
log line and forgotten, so "why did it merge those two notes" had no
answer and "what has it been doing to my memory" had none either.

Memory that silently rewrites itself and cannot be inspected is a trust
problem for a privacy-first product, so every adjudication was written
as a durable record (`BucketConsolidations`).

Every verdict is written here, including `keep_distinct` — the log is
both the audit trail and the record of which clusters have already
been decided:

```
lobslaw memory consolidations
lobslaw memory consolidations --verdict merge --since 168h
lobslaw memory consolidations --owner user:alice --full
```

Offline, like the rest of `lobslaw memory`.

**Every verdict is recorded, including `keep_distinct`.** "Why did it
*not* merge these" gets asked as often as the opposite, and a log of
changes alone cannot answer it.

**A decision that failed to apply is recorded as attempted**, with the
error. That is precisely when a user notices something is wrong, and a
log that showed nothing would hide the case it exists for.

**Source ids outlive the originals.** After a merge the log is the only
remaining record of what went into the consolidation.

**Owner-scoped**, like the records themselves — a consolidation log
that leaked across owners would describe one person's memories to
another.

Bounded by 90 days or 5000 entries, whichever bites first, pruned by
Dream itself. A second scheduled task to tidy after the first is one
more thing to misconfigure.

## Dream-time adjudication

Long-term records only, once per night, on whichever node holds
leadership.

```
findClusters(threshold 0.92, long-term)   deterministic, per owner
        ↓  clusters not already decided
adjudicator.AdjudicateMerge(cluster)      one LLM call per cluster
        ↓
merge         → remember(consolidated) then forget the sources
supersedes    → both kept, verdict indexed
conflict      → both kept, verdict indexed, raised as a challenge
keep_distinct → recorded, so the cluster is never re-asked
        ↓
ConsolidationRecord  (+ dispute index for conflict/supersedes)
```

**Clusters are never re-adjudicated.** A cluster id is a hash of its
sorted members, so unchanged membership is the same question — and
asking a model the same question nightly, forever, is how a background
pass becomes a standing bill. The consolidation log doubles as the
record of what has already been decided.

**Nothing crosses an owner.** Clustering refuses cross-owner edges,
and a merge derives its owner from the cluster: a summary of two
people's memories would be owned by neither, and no read-side filter
can undo that afterwards.

**Merges share `Remember`'s persistence implementation.** The single write
door exists so a new writer cannot repeat the two mistakes the old ones made — an
unowned record nobody can read, and an unindexed one nothing can find.
New local-only turn content is refused by `Remember`; Dream merges only
already-stored cluster content and uses the shared internal write path.
It retains the caller's context for embedding restrictions and cancellation.
Local-only commitments stay outside digests because digests enter the
embedding outbox without their source work restrictions.

**Only duplicates are resolved automatically.** A conflict is never
merged, never silently resolved in favour of the newer record, and
never deleted. Dream marks it and asks.

### What clustering can see

`scanClusterCandidates` skips consolidation OUTPUT — more than one
source, or a single source with a scope other than `episodic`. The
test used to be "has any SourceIds", which stopped being right when
every memory gained a paired vector: `Remember` writes one whose
SourceIds name its own episodic record, so the old test excluded every
memory in the store. Clustering examined nothing, which looks exactly
like finding nothing.


## Dream challenges

A conflict is the one verdict Dream cannot act on: two memories that
cannot both be true, and nothing in either says which. Marking it at
recall time tells the model the ground is uneven. It does not make the
ground even — only the person whose memories these are can do that,
and only if somebody asks them.

So an unresolved conflict becomes a question, in the adjudicator's own
words, because that is what the prompt asks it for: *"Are you
vegetarian, or was the steak the exception?"*

### When it is asked

Not when it is found. Dream runs at 02:00 and says nothing. There are
two ways the question comes up, and between them they cover everyone:

1. **The next time the user says something** — the question rides out
   on the reply (`gateway.DreamChallengeNotice`, through the same
   notice slot the self-taught review queue uses). No hour gate:
   somebody typing is somebody awake.
2. **A scheduled message, for the user who says nothing.** After each
   pass, anybody with a live contradiction and nothing already due to
   them gets an ordinary commitment at 09:00 in their own timezone —
   the same mechanism "remind me on Tuesday" produces, which already
   knows how to reach a person through the channels they subscribe to.

**If the agent is already going to speak to them, nothing new is
scheduled.** Anything due inside a day starts a conversation the
question can ride on, and two messages about things that could have
been said in one is the agent being a nuisance.

**One ask per dream cycle.** A contradiction that survived another
night has earned another mention; one raised this morning and not
answered has not, because nothing has re-examined it since. "Has dream
run since I last asked" is read from the session records the pass
writes for itself, so there is no second place for it to be wrong.

**Nothing expires.** A challenge is not a queue item with a TTL — it
lives until the memories stop disagreeing, and is re-raised each cycle
until they do. Expiring it would turn "nobody answered" into a
decision nobody made.

Answering happens through the tools that already exist:
`memory_correct` and `memory_forget`. Nothing new to learn, and the
resolution is a memory operation like any other — owned, audited, and
undoable by the same means.

Questions are owner-scoped at the source rather than filtered
afterwards, because they quote the memories. One surfaced to the wrong
person is a leak, not a mis-delivery.

## Retention tiers

| Tier | Source | Dream treatment |
|---|---|---|
| `session` | Tool outputs, transient context | Pruned aggressively; NOT merge-eligible |
| `episodic` | User turns on channels | Scored + consolidated; NOT merge-eligible today |
| `long-term` | Explicit "remember this" or consolidation output | Never auto-pruned; the only tier a consolidation pass may rewrite |

Consolidation passes filter to `long-term` only, so session chatter can never accidentally be consolidated into persistent memory. The rule outlived the merge phase it was written for and binds the pinned pass the same way.

---

## Forget semantics

Aggressive by design:

1. Match sources by query / tags / before / explicit IDs.
2. Find all consolidated records whose `SourceIds` intersect the matched set.
3. Delete matched sources AND all intersecting consolidations (not just the overlapping SourceIDs — the whole consolidation).

A consolidation retains its source's content in both text and embedding space, so "forgetting one source and re-consolidating" would leak the forgotten input via the surviving summary. Deleting the whole consolidation is the safe choice. The next Dream run rebuilds consolidations from surviving sources, so there's no permanent information loss — only rebuild cost paid lazily.

See aide decision `lobslaw-forget-cascade`.

---

## Sessions

A **session** is the durable transcript of one conversation on one channel. It is deliberately *not* memory:

| | Episodic memory | Session transcript |
|---|---|---|
| Holds | what the agent chose to remember | every message, verbatim |
| Written by | the agent, via `memory_write` / turn ingest | the channel, every turn, unconditionally |
| Scored / consolidated | yes (Dream) | never |
| Read for | semantic recall across time | replaying *this* conversation |
| Forgettable | yes, by content match | dropping a thread, or superseding one turn |

Both exist because they answer different questions. "What do I know about James's deploy preferences?" is memory. "What did we just say to each other?" is a session. Before sessions, the second question was answered by a per-process in-memory map that died on restart.

### Why both, rather than one pointing at the other

Every turn's text is therefore written twice: an `EpisodicRecord` (lossy, scored,
consolidated by Dream, pruned at 24h under `RETENTION_SESSION`) and a
`SessionMessage` per message (verbatim, ordered, capped). The obvious
simplification is to collapse that — episodic keeps the embedding plus a
`session_id:seq` pointer, and the text lives once.

It was considered and rejected, because it inverts the dependency. Memory is
meant to outlive the conversation — that is the whole point of the split — and
under a pointer a durable consolidated memory would depend on a transcript that
is capped, evicted oldest-first, and hard-deleted by `Forget`. "Forget this
thread" would then blow holes in memories that were never about that thread. The
expensive artifact is the embedding, which is not duplicated either way, and the
duplicated text is `RETENTION_SESSION`, so the pruner clears it within a day.

The pointer exists anyway, as metadata rather than as the storage model:
episodic records carry `session_ref`, so a recall hit can offer to read the
surrounding thread. It addresses the **thread, not the message** — ingest runs
before the transcript append, so the sequence number does not exist yet. Advisory
either way: a dead pointer means the link is stale, never that the memory is
wrong.

### Storage layout

```
BucketSessions          key: "<channel>:<channel_id>"                 → SessionRecord
BucketSessionMessages   key: "<channel>:<channel_id>:<seq, %020d>"    → SessionMessage
```

The index record carries the retained range (`first_seq`, `next_seq`); message bodies live in their own bucket. Two consequences worth knowing:

- **Zero-padding is load-bearing.** bbolt orders keys bytewise, so `%020d` makes lexical order identical to sequence order. Without it, message 10 sorts before message 9 and a transcript silently scrambles on the tenth message.
- **The `:` separator is load-bearing too.** The message prefix is `"<session_id>:"` *including* the trailing colon — otherwise session `rest:1` would prefix-match `rest:10`'s transcript. Channel and channel-id are both rejected if they contain `:`, same rule as channel state.

Transcript reads use `Store.ForEachPrefix`, which cursor-seeks to the session.
`LoadRange` seeks to the first sequence after its lower bound and stops at its
upper bound, decrypting and decoding only that interval. Compaction reads pending
summary metadata and the title through `Describe`, without reading message bodies.

**Who a channel-id belongs to is the channel's business.** The store enforces the key shape and nothing about ownership, because ownership isn't uniform: a Telegram channel-id is a *chat*, deliberately shared by every member of a group, while a REST channel-id is `"<escaped-user>/<client session_id>"` so two callers picking the same id get two conversations. A `rec.UserId` check in the store would break the first case to fix the second. Channels that mint ids from client input scope them; channels whose ids are already an address don't need to. What the *agent* may read across those conversations is a separate question, answered in [Transcript visibility](#transcript-visibility).

### Append is one raft entry per turn

`SessionAppendRecord` bundles the updated index record, the turn's messages, and the keys the trim evicted. The FSM applies evictions, then bodies, then the index record last — so a crash mid-apply leaves unreferenced messages (harmless; the next trim reclaims them) rather than an index promising messages that aren't there. All of it now commits in one `Store.Batch` bbolt transaction, so an error rolls back the whole batch and the order is kept as a second guard. Every put uses the store's cipher.

Purging a session uses the same batch API: a bbolt cursor deletes its message
prefix without decrypting values, then deletes the session record in that
transaction. The trailing `:` keeps neighbouring session IDs outside the purge.
Both paths still run inside `FSM.Apply`, and the last-applied replay marker is
written in the same transaction as the batch, so each successful apply commits
one transaction regardless of message count. `raft.BatchingFSM` is not used.

```mermaid
flowchart TD
    Leader["Leader: scan session prefix for superseded turn_id; collect EvictKeys"] --> Entry["Existing SessionAppendRecord: index, messages, evictions"]
    Entry --> Apply["FSM.Apply holds f.mu"]
    Apply --> Batch["Store.Batch: one bbolt Update"]
    Batch --> Append["Append: evictions, sealed messages, sealed session record"]
    Batch --> Purge["Purge: key-only prefix cursor deletes, session record delete"]
    Append --> Outcome{"Callback succeeds?"}
    Purge --> Outcome
    Commit["Commit all session changes"]
    Outcome -->|no| Rollback["Roll back all session changes"]
    Outcome -->|yes| Marker["Same transaction: last-applied marker"]
    Marker --> Commit
    Commit -->|disk refuses: ErrStorage| Halt["Halt; nothing written, marker not advanced"]
    Rollback -->|decided rejection| Separate["Separate last-applied write (nothing else was written)"]
    Rollback -->|ErrStorage| Halt
```

**Trimming is computed on the leader and shipped inside the entry.** The FSM has to be deterministic across live apply and log replay; recomputing "which messages are too old" at apply time would make replay depend on state the original apply didn't see. Same class of bug as the claim-expiry one documented in `fsm.applyClaim`.

System messages are dropped on write: promptgen rebuilds the system prompt every turn from live SOUL state, the tool list, and the current time, so a persisted copy would replay a stale identity.

### Superseding a turn

`SessionService.Supersede` reuses `SessionAppendRecord`: the leader scans only the
session's message prefix, matches the existing `SessionMessage.turn_id`, and ships
all matching keys in `EvictKeys` alongside the replacement messages and updated
index. Normal trimming still applies. Every message of the old turn is removed,
including intermediate assistant/tool messages; unrelated turns and neighbouring
sessions survive. Replacement messages receive fresh, increasing sequence numbers,
so the retained range can contain gaps.

The same FSM batch evicts and appends atomically. Apply never scans or decides
which turn to remove. No new log type, protobuf field, enum value, bucket or data
contract is introduced; older binaries already apply these exact deletions and
inserts. A leadership loss cannot forward the prepared replacement. The service
rejects follower replacement before scanning and submits through `ApplyContext`.
The same append entry clears the running summary and its boundary only when the
replaced turn intersects the summarised range, or no original message keys remain
after trimming, so retracted content cannot survive only in the summary.

### Leader-only, with a degraded mode

Session writes go through raft and are therefore leader-only, like every other write in this package — there's no forwarding layer. A turn handled on a follower gets `memory.ErrNotLeader`.

The gateway does not treat that as fatal. `conversationLog` keeps an in-memory cache in front of the durable store; a failed durable write leaves the conversation coherent for the life of that process, and the durable copy resumes once leadership settles. A durable read that returns *nothing* also falls through to the cache, which is what stops a leadership change mid-conversation from looking like amnesia.

The honest limitation: on a follower, history still doesn't survive a restart. Leader forwarding is the fix and isn't built.

### Compaction

`SessionRecord` carries a running `summary` plus `summary_through_seq`. The
memory layer only stores it — the summariser is an LLM call and lives in
`internal/compute`, per the deterministic/interpretive split at the top of this
document. `compute.Compactor` is the caller that composes the two.

`LoadTranscript` returns the summary and only the messages after it, so the
compacted head is represented once rather than twice.

At data contract 19, each append ratchets `SessionRecord.routing_floor` alongside
the sticky session `local_only` marker; both are refused at contracts 17 and 18 and
survive retention and folding until Forget. `WorkRestrictions.local_only` requires contract 17.
Compaction restores the snapshot's restrictions before summary and title calls;
the queue's context merge independently protects coalesced jobs.

The first dispatch applies the replay budget for each attempted provider to
the retained tail. The first successful request chooses the history carried
into later rounds. An omitted `tail_tokens` uses 12% of the configured or
detected window (1,000–64,000 tokens). Each background compaction reads the
summariser's current window. An omitted summary cap uses 2.5% (256–8,000 tokens)
and an omitted tool excerpt limit uses two thirds of the summary allowance
(256–4,096 characters). The request states the summary length budget and the
compactor caps the stored output. Unknown windows use the fixed fallback for
each provider's respective settings.

| Window | Tail tokens | Summary tokens | Tool excerpt | 70% of fitted prompt budget with the default reserve |
|---:|---:|---:|---:|---:|
| Unknown | 4,000 | 600 | 400 | — |
| 32,000 | 3,840 | 800 | 533 | 14,650 tokens |
| 64,000 | 7,680 | 1,600 | 1,066 | 31,450 tokens |
| 128,000 | 15,360 | 3,200 | 2,133 | 65,050 tokens |

Replay and compaction use the same turn and tool-round boundaries, costed
after replay elision. Replay can exceed the soft target while uncovered rows
await a fold. If the request still exceeds the provider's fitted budget after
tool output is shortened, compute omits the oldest replay groups for that
request and logs the pending summary coverage. The omitted rows stay on disk
for later folds. The index and rows are read in one snapshot.

After a durable append, the gateway coalesces compaction requests by session
and spaces the start of successive jobs by at least 15 seconds. A fold can
be due at the planned replay cut or when uncovered rows exceed the retention
target. It can also fold complete groups older than the verbatim keep count
(40 by default), using the configured aged-out token trigger. The default
trigger also reacts at 70% of the fitted prompt budget, using reported usage
when available and the fitted estimate otherwise.

Retention prefers evicting covered rows. Uncovered rows can stay up to twice
the configured message target to give compaction another opportunity. At the
hard cap, the store evicts the oldest rows and logs if they were uncovered.
A fold commits only if the current session index still matches its input
snapshot. A reset, edit, append or already committed fold invalidates that
snapshot. Durable compaction resumes when data contract 16 is active.

A failed fit logs the estimated system prompt, tool definitions, recalled
context, summary, replayed history, and live turn evidence after withholding,
along with the window and reply reserve. The component counts sum to the
estimated prompt total. The gateway caches the last refusal for `/status`;
clearing or expiring the conversation cache removes the diagnostic.
The peer turn RPC carries the same counts for a gateway on a separate node.

### Search and titles

`SearchTranscripts` is a **lexical** scan, not semantic. Episodic memory
already embeds every turn and answers "what do I know about X" through
`memory_search`; what it cannot do is find the exact words in the exact thread —
a command that was run, an error string, a name. Building a second embedding
pipeline over the same content would duplicate the cost for a worse version of a
capability we already have.

It is also a **full scan** of every session's every message — no index. That is
fine at one-session-per-live-chat scale, which is what a personal deployment is;
it is the first thing to reconsider if a deployment ever holds thousands of
threads.

It tokenises like `memory_search` (see [Hot-path recall](#hot-path-recall)), so
`docker compose up` finds `docker-compose up` and `東京在哪` finds `我住在東京`.
A query with no surviving term, such as `ls`, is matched whole. Each scan
decodes only seq, role, content and turn id into reused buffers.

Results are ranked by relevance with recency as a multiplier. A matching
message scores the share of query terms it contains. A session scores its
best message plus a volume bonus, `0.1·ln(1 + rest)` capped at 0.2, times
`RecencyWeight(updated_at)`, which falls from 1 toward a floor of 0.5. Age
can therefore at most halve a session's score. A two-year-old full match
scores about 0.50: it beats a fresh match on one of three query terms
(0.33) but loses to a fresh match on two of three (0.67). The live thread
wins a tie, and more matches only tilt the order.

Scheduler-originated messages count for a quarter (`scheduledTurnWeight`).
The signal is the existing `turn_id`, which the scheduler stamps with
`memory.ScheduledTaskTurnPrefix` or `CommitmentTurnPrefix`. Sessions carry
no source field, so demotion is per message. Because the bonus cap is
below `recencyFloor − scheduledTurnWeight`, no volume of cron output
outranks one full human match at any age, yet it stays findable when it
is the only match.

Today a scheduled turn reaches a transcript only one way: it pauses for
approval and is resumed in Telegram or Slack, which records the resumed
turn under the task's turn id. `runTaskAsAgentTurn` and
`runCommitmentAsAgentTurn` discard the turn otherwise. The demotion is
in place for when scheduled turns are recorded routinely.

Snippets are the best-covered messages, later first on a tie, not the
first N in sequence. They are windowed around the match so a 10 MB tool
result doesn't arrive in the agent's context.

`Title` is generated once, on a conversation's first compaction — the summary is
exactly the input a title needs, and a conversation long enough to compact is
long enough to be worth finding again.

### Transcript visibility

The store holds every conversation the node has ever had, from every user of
every channel. The agent's `session_search` / `session_list` / `session_read`
tools read across all of it, so they are scoped per turn. The rule, implemented
by `compute.TurnIdentity.Visible`:

1. **The conversation the turn is in is always readable** — same `channel` *and*
   `channel_id` as the current turn, whoever the record says opened it.
2. **Any other conversation is readable only when its `user_id` matches the
   turn's caller.**

Clause 1 is not a loophole, it's the group-chat case: Telegram shares one
session across every member, and `rec.UserId` is whoever spoke first. Ownership
alone would refuse the second member the conversation they are visibly having.
Clause 2 is what stops a shared bot handing user B snippets of user A's threads
— `UserIDScopes` in the Telegram config exists precisely because a node often
has more than one user.

#### Ownership and who may read a record

Every user-originated record carries an `owner` — a principal reference
(`user:alice`, or `chat:telegram:-100…` for something belonging to a conversation
rather than a person) — and a `visibility` of `PRIVATE` or `SHARED`. Reads take
a `memory.Audience`, and the type is the point:

```go
memory.For(principal)   // owned-by-them, plus shared, plus legacy
memory.Everyone()       // spelled out; three callers, each already holding the store
memory.Audience{}       // matches nothing
```

Search used to take a `scopeFilter string` where `""` meant everything, and both
production callers passed `""` — `memory_search`, and worse the `ContextEngine`,
which injects recalled memories into the system prompt **on every turn with no
tool call in front of it**. On a shared node that put one user's memories into
another's prompt before they had said anything. The fix is not that two callers
were careless: it is that the dangerous value was the easy one to write. The
zero `Audience` now matches nothing, so forgetting it yields empty results
rather than everyone's memories, and `TestNoUnscopedVectorSearch` parses the
tree and fails on a string in that argument position.

**An unowned record is readable by nobody** — only `Everyone()`, the operator
path, reaches it, so anything that does slip through can still be cleaned up.

There was briefly a carve-out making unowned readable by all, on the grounds
that an upgrade must not hide an existing node's entire memory. lobslaw has
never been deployed, so no records predate the owner field and that carve-out
guarded the empty set — a standing fail-open protecting a population that
cannot exist.

Nothing writes an empty owner either: every `types.Claims` construction in the
tree yields a user id — `anon` for unauthenticated REST, `webhook:<name>`,
`scheduler`, the Telegram identity. So an unowned record means a bug upstream,
and `EpisodicIngester.IngestTurn` refuses to write one rather than persisting
something nothing can recall.

An *owned* record with `UNSPECIFIED` visibility is likewise treated as private:
a writer that forgets the field must not silently publish.

`owner` is deliberately not `scope`. That field is a category (`episodic`,
`default`), and `Claims.Scope` is a permission tier — neither identifies a
person, and overloading either a third time is how the original bug hid.

#### Reading across owners

Someone has to be able to read across owners — an operator recovering a
deployment, or clearing up after a person who has left. Operator authority for
that is deliberately split in two. Machine operations (backup, restore, node
lifecycle) are authorised by an mTLS client certificate; access to a *person's*
data is authorised separately, by a principal holding `role:operator`, and a
certificate alone never grants the unrestricted audience.

The data half is what is built. `Claims.Roles` arrives either from a token's
`roles` claim or, for channels with no token, from `[[user]] roles` in operator
config resolved by principal. `TurnIdentity` carries it so a builtin can put the
turn back through the policy engine without holding the request's claims.

**Holding the role is not the grant.** Every widening goes through
`compute.CrossOwnerAuthorizer`, implemented over the policy engine as
`memory:read:any` on `memory:*`:

```go
readAudience(ctx, turn, authz)  // Everyone() only when policy says allow
```

The obvious implementation — `claims.HasRole("operator")` at the point of the
read — gives a deployment exactly two states: reads nothing of anyone else's, or
reads everything always and silently. An operator who wants their own access
narrowed to one owner, gated, or revoked for a week has nowhere to say so.
Routing it through a rule makes the widening something with a subject, an
effect, and a priority. `deny` and `require_confirmation` both refuse:
`ContextEngine.Assemble` and the `Forget` scope check have no user in front of
them to confirm with, and an effect an operator chose to slow something down
must not become the one that speeds it up.

**A nil authorizer never widens.** A deployment that has not wired one has not
said operators may read everything, and reading silence as universal read turns
an incomplete wiring into a breach that nothing in the logs distinguishes from
normal traffic.

**Every widening is an audit event.** The authorizer appends to the hash-chained
log — actor, rule id, effect — before returning true, which is why the policy
check and the audit write live in one implementation in `internal/node` rather
than at each reading call site. The complaint that motivated the operator role
was an audit trail the subject could write; a reader that forgets to log cannot
exist if logging is not the reader's job.

Applies at `memory_search` (both the semantic and substring strategies),
`ContextEngine.Assemble`, and `memory_forget` / `memory_correct`.

#### Consolidation and forgetting

Dream **never clusters across owners**. Consolidation replaces a cluster's
members with one summary carrying all their `SourceIds`, so a cross-owner
cluster would mint a record holding two people's memories and owned by neither
— and unowned reads as legacy, so everyone would see it. No read-side filter can
undo a merge after the fact. Two similar memories held by two people are not
duplicates; they are a coincidence. `applyMerge` re-checks and refuses rather
than trusting that guarantee, because the cost of it failing is unrecoverable.

A consolidation inherits its members' owner and the **most restrictive** of
their visibilities: a summary of anything private is private, or one shared
member in a cluster would publish the rest.

`Forget` takes a `requester` and will not delete what that principal cannot
read. The scoping happens *before* the `SourceIds` cascade, so a record filtered
out cannot pull its consolidations down with it. An empty requester is
unrestricted for operator tooling and peer nodes reaching the RPC over mTLS.

The agent's `memory_forget` sets a requester from the turn, so the model never
reaches the unrestricted path by default. A caller the policy engine has granted
`memory:read:any` is the exception: the RPC has one field for whose read this
is, and a caller excused from ownership filtering has nothing to put in it, so
the widened form is the empty requester. The principal is not lost by that — the
authorizer names it in the audit entry before the call is made.

### Where identity comes from

`TurnIdentity` travels on the request context, attached once per turn in
`Agent.runLoop`, and is the only source of caller identity for any builtin —
not just the session tools. It carries the user, their permission scope, the
roles they hold, the conversation address, and the timezone.

It is deliberately *not* in the tool-argument map. That map is built from the
model's own JSON, so a value read out of it is a value the model can choose.
This was not hypothetical: identity used to be injected there as synthetic
`__user_id` / `__chat_id` keys, and the injection was conditional on the request
carrying each field — so on a turn with no channel origin (a scheduled task, a
webhook, a research worker) the model's own value survived. `notify` chose whose
devices to ring from it, `commitment_create` chose whose chat a reminder fired
into, and `oauth_start` stamped who initiated a credential flow into the audit
log. `__scope` was never injected by anything, so the scope prefix on that audit
field could only ever have come from the model.

Scrubbing the map before injecting would have closed those instances without
closing the class: trusted and untrusted values would still share one namespace,
separated by a naming convention a new contributor has no way to discover. A
context value cannot be reached from inside the model's output at all.

Identity is resolved through the operator's `[identity.aliases]` map before any
of this: `TurnIdentity.UserID` is what the channel called the caller
(`tg-@alice`, a REST subject) and is kept for audit, while `TurnIdentity.Principal`
is the canonical identity that ownership and visibility are decided against.
Authorising on the raw id makes one human several — they stop finding their own
history the moment they switch app — and authorising on nothing makes everyone
one person, which is the bug.

`TestBuiltinsDoNotReadIdentityFromArgs` parses this package and fails on any
handler that reads a retired identity key out of a map, so the invariant is
enforced rather than remembered.

Three properties worth keeping:

- **Identity travels on the context** (`compute.WithSessionScope`, attached once
  per turn in `Agent.runLoop`), never in the tool arguments. Tool args come from
  the model, and the synthetic `__user_id` / `__chat_id` args are only
  overwritten when the request carries those fields — good enough for
  attribution, not for an authorisation decision. Same reasoning as `clampArg`:
  the model does not widen its own reach by asking.
- **Filtering happens before the result limit**, which is why
  `SessionBrowseQuery.Visible` and `SessionBrowser.Recent` take a predicate
  rather than being filtered by their caller. Filter afterwards and a busy
  shared node fills the window with threads the caller can't see and then
  discards them, so their own results vanish.
- **A refused `session_read` and a non-existent conversation give the same
  answer.** Distinguishing them turns the tool into an oracle for "does user X
  have a thread with chat id Y", and chat ids are guessable.

A context with *no* scope is unscoped and sees everything. That is deliberate,
and it is only safe because of who can reach it: the agent loop attaches a scope
to every turn, including anonymous ones, so nothing the model drives arrives
without one. Bare contexts come from operator tooling (`lobslaw session` reads
the store directly) and the compactor — callers that already hold the whole
database. Any new driver of these builtins must attach a scope.

Known consequence: scope identity is `Claims.UserID`, which is per-channel
(`tg-@alice`, a REST subject), not a cluster-wide person. A solo operator using
both Telegram and the REST API has two identities and will not find one
channel's threads from the other. Cross-identity aliasing is a mapping we don't
have; a false negative costs recall, a false positive is the leak.

### Retention

`gateway.session_max_messages` (default 200) sets the per-session retention
target. The store evicts covered rows first and allows uncovered rows to build
up to twice the target before evicting the oldest. The gateway supplies all
retained rows after the summary watermark. Raising retention can increase
disk use, Raft snapshot size and the replay sent while coverage is pending.
Each request with a known provider window still fits against that window's
budget.

The retained transcript remains available for search and export. Idle
sessions have no age-based expiry.

---

## Upstream tracking

No active Go proposals that would simplify this architecture today. HNSW-backed vector search (post-MVP upgrade path for FindClusters + Search over larger stores) is tracked in DEFERRED.md.

The memory-service primitives defined here are stable; the open work is interpretive, not structural — a real Adjudicator would let Dream consolidate rather than only cluster, and contradiction detection returns with it.

---

## Pinned memory

The archive plus per-turn recall means a vector miss on "prefers terse
replies" makes the turn behave as though it were never said. Some facts
cannot be subject to a retrieval hit, so they go in the system prompt
every turn instead.

Two blocks, kept as separate records — a profile is about a person and
notes are about an environment, they are edited for different reasons,
and one overflowing must not squeeze the other:

| Block | Contents | Default cap |
|---|---|---|
| `profile` | who the user is | 1375 chars |
| `notes` | conventions, quirks, environment facts | 2200 chars |

Configurable as `memory.pinned_profile_chars` / `memory.pinned_notes_chars`.
**Characters, not tokens**: a character count is model-independent, and
a limit that moves when the tokeniser changes is not one an operator
can reason about.

### The cap is the feature

A write past it **errors** rather than truncating. Silently dropping
the tail would remove the pressure that forces curation *and* lose the
content. The error reports current usage so the model can decide what
to consolidate rather than guessing.

At 80% Dream is asked to propose a tidy-up asynchronously. The cap
creates the pressure; Dream does the work — which is where this
improves on hermes, who have no background consolidator and so force
the model to consolidate in the same turn.

### Frozen per session

The blocks sit in the part of the prompt a provider caches. Reading
them fresh each turn would mean every write invalidated the prefix for
the turn after it — always-on *and* never cached, the worst of both.

So writes are durable immediately and the **rendered snapshot** is
frozen for the session. That is hermes's trick, stated in their
`memory_tool.py`:

> Mid-session writes update files on disk immediately (durable) but do
> NOT change the system prompt — this preserves the prefix cache for
> the entire session.

A session boundary is not observable here (a Telegram conversation has
no end), so it is approximated by a 30-minute window. Snapshots are
keyed on conversation **and** user: in a group chat the prefix flips as
speakers alternate, which costs cache hits. The alternative would be
showing one participant's profile to everybody.

### Editing

By unique substring, not by id. An id-addressed store means the model
must read an index before it can change one line — a round trip to edit
a sentence. An ambiguous fragment is **refused rather than guessed at**:
editing the wrong memory is worse than being told to be more specific.

### Two guards worth knowing about

**promptguard on write.** These blocks are agent-written and land in
the most privileged position in the request. That the *store* is
trusted says nothing about the *content* — a fact learned from a
fetched page can carry an instruction, and pinning it would put that
instruction in system position on every future turn.

**A per-turn failure cap.** A hard cap plus "consolidate now" is a
livelock waiting to happen. hermes added
`_MAX_CONSOLIDATION_FAILURES_PER_TURN = 3` after a fragile replace/add
loop *"suppressed the user's reply"*. After three failures the tools
return a terminal **non-error** telling the model to stop and answer —
non-error because an error invites another attempt — and stop touching
the store entirely. A memory side effect must never cost somebody their
reply.

The user is taken from the turn identity, never from a parameter: a
user id the model can supply is one a prompt injection can supply, and
writing into somebody else's always-on block would put attacker text in
their system prompt forever.

---

## The self-taught store

Provenance by **location**, not by tag. If a record is in
`BucketSelfTaught`, the agent authored it — there is no marker to
forget, forge, or lose.

| Property | Why the separate store buys it |
|---|---|
| Provenance | structural, not remembered |
| Disable | a capability boundary, not a branch |
| Blast radius | "forget everything you taught yourself" is one operation |
| Audit | "show me what it decided on its own" is one namespace scan |
| Curator scope | the curator's domain *is* the store |

The boundary is behaviour: an episodic record is data the model *may*
retrieve and weigh; a skill or a pinned entry is an instruction it
*follows*. Those deserve different custody.

### The switch

```toml
[self_learning]
mode = "propose"   # "off" | "propose" | "auto"
```

Three states because "on/off" is the wrong shape here — it leaves no
room for *"write it down but do not act on it until I have looked"*,
which is the setting most people want and the default.

**`off` is enforced at wiring.** `wireSelfTaught` builds nothing and
every dependent is *absent*. "The capability is not present" is a
different and stronger claim than "the call sites check a flag", and
the second is not what an operator disabling this is asking for. An
unrecognised mode is off: a typo must never be the reason an agent
started following its own instructions.

The mode decides an artefact's initial state, **not the caller** — a
caller that could choose would eventually choose ACTIVE somewhere and
the operator's setting would stop meaning what it says.

Before storage, promptguard scans the name, description, body, bundled file paths
and contents, and refinement rationale. Anything it flags needs human review even in
`auto` mode: a new artefact stays proposed and its findings are logged at Warn, and a
refinement waits as a pending revision with its findings in the rationale, leaving the
active version in force. Clean artefacts and refinements still activate automatically in `auto` mode.
Opening a proposal for review scans it again; those results are not stored.

`outside_content` on the record and on its pending revision is true when the evidence
held untrusted content. False means unknown, never clean. It is shown, not acted on, so
it needs no data contract. Older nodes may drop it when they approve or replace an
amendment, and refuse to export or import an archive that holds it.

### Archive, never delete

Deletion is not a lifecycle transition. For a product whose pitch is
trust, an agent that can silently erase evidence of what it taught
itself is the wrong default.

```
lobslaw learned list
lobslaw learned list --archived
lobslaw learned discard --apply       # archives everything unpinned
lobslaw learned restore <id> --apply  # comes back PROPOSED, not ACTIVE
```

Restoring returns something as a proposal because archiving implied a
decision, and putting it straight back in force skips it.

Pinned artefacts resist archiving and `discard` both: somebody who
decided an artefact is worth keeping should not have to defend it every
fortnight.

Archiving is two writes (the FSM routes by state, and a record cannot
be in two buckets atomically). A crash between them leaves a copy in
both; the live listing filters `ARCHIVED` out, so the duplicate is
invisible and the next archive clears it. The failure mode is a stale
copy nobody reads — the right side to err on for a store whose promise
is that nothing is lost.

### New, or a refinement?

Exact-name matching only catches a proposer that reuses the same
string. "tidy-notes" and "tidying-notes" are two artefacts doing one
job, and nothing downstream can reconcile them — the curator has no
basis to merge them, and the model sees two index entries contradicting
each other about how to do the same task.

So a near-duplicate search runs **before** anything new is accepted,
and the proposer has to say which it is:

```go
Propose(ctx, rec, ProposeIntent{Refines: "skill:tidy-notes", Rationale: "..."})
Propose(ctx, rec, ProposeIntent{Distinct: true})
```

With neither, a candidate scoring above `SimilarityThreshold` (0.72) is
**refused** — carrying the candidates in the error, so the proposer can
decide without a second round trip. Refuse rather than guess, the same
call the pinned-memory editor makes for an ambiguous match: picking
wrong produces a second instruction for one job.

Two signals. **Lexical always runs** — no dependency, cannot fail, and
catches the common case of a near-identical name. **Semantic runs when
an embedder is wired**, catching what lexical cannot ("tidy-notes"
against "organise-scratchpad"). The higher of the two wins rather than
an average: a pair that is lexically identical and semantically distant
is still a collision, and averaging would hide it.

A configured embedder that *errors* fails the propose rather than
silently degrading to lexical. The check exists to stop duplicates, and
quietly skipping half of it produces exactly what it was wired to
prevent.

Threshold is lower than the 0.88 used to cluster memories, because the
costs are asymmetric: a false positive costs one extra field on a call,
a false negative creates a permanent duplicate.

**Not auto-adjudicated**, deliberately. `Adjudicator` decides
merge/conflict/supersedes for *memories*, and reusing it here would
look consistent and be wrong — a memory is data the model may weigh, a
skill is an instruction it follows, and silently merging two
instructions produces a third nobody wrote.

### Refinements stage; they do not displace

A refinement lands as `record.Pending`. **The active version keeps
working.**

```
ACTIVE v1  ──propose refinement──>  ACTIVE v1 + pending
                                          │
                                    accept │ reject
                                          ▼
                                    ACTIVE v2   /   ACTIVE v1 unchanged
```

Without this, a skill used successfully for a month stops loading
because the agent had an idea about improving it. Approving swaps the
staged body in and bumps the version in one write; rejecting leaves the
live version byte-identical.

A rationale is **required** on a refinement — a diff with no reasoning
is one nobody can approve with any confidence.

An exact-name collision routes as a refinement whether or not the
proposer noticed, rather than overwriting.

In `auto` mode a clean refinement applies directly, because there is nothing
to wait for — that is what the operator asked for by choosing auto.

```
lobslaw learned pending
lobslaw learned accept <id> --apply
lobslaw learned reject <id> --apply
```

### Version history

Every superseded version is snapshotted before it is replaced, so a
refinement that turned out worse can be undone without the original
being rewritten from memory.

```
lobslaw learned history <id>
lobslaw learned rollback <id> <version> --apply
```

A rollback is itself a **new version**, not a reuse of the old number —
two different records at one version would stop the history being a
sequence anybody can reason about — and the version rolled away from is
snapshotted first, so rolling back to the wrong one has not destroyed
what you were on.

**`self_learning.history_depth`** (default 10) bounds it. Named for
what it bounds: `keep_versions` does not say whether the active version
counts, which is the first thing anybody asks. It counts **prior**
versions; the active one is always kept and does not count.

Bounded because it is not free — every version lives in the log and in
every snapshot thereafter, on every node. Unbounded history is a
store-growth problem that surfaces months later as slow snapshots.

History keys are zero-padded (`skill:tidy@00000007`) so a prefix scan
is version order. Without the padding v10 sorts between v1 and v2, and
"the oldest version" becomes whichever one looks smallest as a string.

### Size limits

Every raft apply replicates to every node and lives in snapshots
thereafter, so one oversized artefact bloats every node permanently.

| Limit | Default | Config |
|---|---|---|
| per file | 256 KiB | `self_learning.max_artefact_file_bytes` |
| per artefact | 1 MiB | `self_learning.max_artefact_total_bytes` |

Exceeding either **fails the write and names the offending path** —
rather than splitting, truncating, or accepting with a warning. The
author is the only party positioned to fix it, and "too large" without
saying which file leaves them guessing at a bundle they may not have
assembled by hand.

Total is checked separately from per-file, or a bundle of a hundred
just-under-limit files would pass.

The store holds instructions, not payloads. Anything genuinely large
belongs in storage, content-addressed, with only its digest travelling
in the log.

### Usage counters

A bucket, not a sidecar file, for reasons stronger than tidiness:
counters inside a manifest would invalidate its digest and break
verification; a per-node file is invisible to peers, so every node but
one would compute staleness from partial data; and the FSM already
provides the atomicity a sidecar needs `fcntl` locking for.

**Batched in-process and flushed**, never one `raft.Apply` per use.
Counter bumps are high-frequency and low-value, and paying consensus
for each is the obvious way to make this worse than the file it
replaces. Losing a handful of counts to a crash is acceptable; losing
the write path to contention is not.

---

## Staging what the agent writes

```toml
[memory]
write_approval = true    # off by default
```

Memory that silently self-modifies and cannot be inspected is a trust
problem. `lobslaw memory list` and the consolidation log answer *what
happened*; neither answers *may this happen*, and the write lands
either way.

With the flag on, every `memory_write` the agent makes is staged for
approval before it runs:

```
The agent wants to write a memory.
  remember: john prefers terse replies (tags ["preference"])

  [ once ]  [ this conversation ]  [ always ]  [ no ]
```

**Everything the agent writes**, not a guessed-at subset. A boundary
drawn around "facts about the user" has to be inferred, and inference
gets it wrong in both directions — missing the thing you cared about,
and asking about a working note you did not.

### It is a policy rule, not a branch

The flag installs a low-priority rule:

| | |
|---|---|
| action | `memory:write` |
| effect | `require_confirmation` |
| priority | lowest expressible |
| id | `config:memory.write_approval` |

That is what makes the answer reusable. **"This conversation"** becomes
a session grant; **"always"** mints a visible, revocable policy rule;
and an operator wanting something narrower writes an ordinary rule that
outranks the default. A branch consulting a boolean would have needed
its own notion of "already approved", and grown a second, subtly
different approval system beside the one R2 built.

The rule is held **in memory**, not written to the rule bucket. That
bucket is raft-replicated operator intent; a rule derived from one
node's config file is neither, and every node writing its own copy at
boot would turn a local setting into contested cluster state.

### Its own action

`memory:write`, not `tool:exec`.

Every deployment allows `tool:exec` on `memory_write` — otherwise the
tool could not run at all — so reusing that action would mean the allow
rule already in place silently satisfied the gate. `RequireApproval`
takes no action parameter, so passing the wrong one is not expressible.

### The prompt carries the content

Unlike a trace span, which carries no content ever, the confirmation
shows what is about to be written. The audience is the difference: a
span goes to whatever telemetry the operator runs, while this goes to
the person being asked to decide. A prompt that withholds the content
cannot be answered on its merits, so it gets answered reflexively —
which is worse than not asking.

Truncated at 200 characters, because a confirmation three screens long
is one nobody reads to the end.

A **denial** carries no content. It is not a question, and the person
seeing it is not deciding anything.


## Unsupported committed entries

The memory FSM stops on an unknown log operation, an unrecognised payload,
or malformed protobuf. It records the failure in memory, leaves the durable
last-applied index at the preceding entry, rejects further application and
snapshot creation/persistence, and signals Raft and the node to shut down.
The diagnostic includes the offending index without logging the entry payload.
Normal deterministic rejections, including a lost claim CAS, still advance the
index. Unknown optional protobuf fields on recognised payloads remain accepted.
A storage failure (a commit or sync the disk refuses, marked `ErrStorage`) halts
the same way without advancing, so the entry applies again once storage is fixed.
So does a local read failure (a record this node cannot read or decrypt), which
would otherwise decide a CAS differently on this replica alone. An entry that
writes stores the applied index in the same transaction as its write, so a
replay never repeats a committed write; one that writes nothing advances it
separately, where replaying it changes nothing.

Retain the node's data directory and upgrade to a binary that understands the
entry before restarting. An incompatible binary stops again when it encounters
that entry. Corrupt entries require operator recovery rather than automatic
skipping. This does not recover entries already skipped by older binaries, and
it does not provide general schema-version negotiation for snapshots or new
semantics in optional fields.

Deploy compatible binaries to every voter before enabling features that write
new log payloads. An incompatible node stops rather than serving divergent
state; losing a voting majority makes writes unavailable. Shutdown is signalled
asynchronously because waiting for Raft from its FSM callback would deadlock.

## Snapshot restore recovery

A failed rollback stops the node and leaves `state.db.restore-*.previous`
(and sometimes candidate/rollback files) beside `state.db`. Startup refuses
these markers because the canonical image may be ambiguous. A successful
publication followed by an old-handle close warning still removes the marker;
a failed marker removal requires inspection before restart.

1. Stop the affected service and its automatic restart loop. For Docker Compose,
   run `docker compose stop SERVICE`; `restart: unless-stopped` does not interpret
   a special recovery exit code. For systemd, stop the unit before inspection.
2. Preserve a copy of the entire data directory, including Raft state and all
   recovery images. Do not delete markers merely to force startup.
3. Use offline read commands with `--recovery-read-only --state-db PATH` and the
   original encryption key to inspect the canonical or `.previous` image.
   This mode creates no buckets and refuses writes and snapshot restores.
   Normal write commands, including `backfill-embeddings`, remain blocked.
4. Recover the node using a consistent database and matching Raft state from a
   verified backup, or rebuild the affected replica from healthy cluster peers
   using the normal membership/rejoin procedure. A standalone database swap is
   insufficient: the Raft applied index must agree with the restored image.
5. After recovery and removal of resolved markers, explicitly start the service.

The read-only bypass is diagnostic access, not evidence that an image is safe
for service. Keep the original recovery files until the node is healthy.

## Connector provenance at learning boundaries

Contract 7 adds trusted provenance to episodic/vector records, sessions,
messages, tasks, inbox items, routines and commitments. `DERIVED` content stays
out of episodic ingest, the post-turn review fork, Dream's candidate scoring,
merge clustering and commitment digestion. Unknown records retain the legacy
rules, including the existing connector tool-name checks. Clean consolidations
and their paired vectors retain clean provenance. Explicit memory writes retain
the live turn's state, so they cannot launder connector text into Dream.

```mermaid
flowchart LR
    Turn[Turn provenance] --> Ingest{Derived or connector tool names?}
    Ingest -->|no| Episode[Episodic record and paired vector]
    Ingest -->|yes| Skip[No automatic memory]
    Stored[Stored records and commitments] --> DreamGate{Derived, existing tool-name check or local-only commitment?}
    DreamGate -->|no| Dream[Score, summarise, merge or digest]
    DreamGate -->|yes| Leave[Leave outside learning]
```

Session indexes retain the most restrictive provenance across appends, summaries
and message trimming. The FSM also combines with committed metadata, so a stale
writer cannot clear derived provenance. Compaction runs for all provenance
values and stores the combined session and folded-message marker with its summary.
A derived summary remains available inside its private session and outside learning.
Missing markers remain unknown; no migration invents clean provenance. During
binary rollout below contract 7, fields cleared before proposal retain the legacy
learning rules.
