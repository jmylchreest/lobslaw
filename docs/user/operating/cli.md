# CLI

The `lobslaw` binary is multi-mode — the same binary handles run, init, doctor, plugin install, cert signing, sandbox-exec helper.

## Subcommand list

```
lobslaw                    # run the node (with --config)
lobslaw init               # interactive config scaffold
lobslaw login              # print a one-time console code; requires LOBSLAW_LOGIN_TOKEN or --token
lobslaw doctor             # config + connectivity checks
lobslaw embed-eval         # score an embedding model on this node's memories
lobslaw context            # the clusters this machine can reach
  context list             # show the configured contexts
lobslaw enrol              # ask a cluster for an operator credential
  enrol request            # generate a key locally and ask
  enrol status             # has the request been answered
  enrol list               # requests waiting (operator)
  enrol approve <id>       # admit one (operator)
  enrol deny <id>          # refuse one (operator)
lobslaw nodeid             # derive a deterministic node ID for this host
lobslaw cluster            # cluster + cert lifecycle
  cluster ca-init          # create cluster CA
  cluster sign-node        # sign a node cert against the CA
  cluster export-operator  # export an OPERATOR keypair — bootstrap only
  cluster reset            # nuke the local raft state (DESTRUCTIVE)
lobslaw plugin             # plugin lifecycle
  plugin install <bundle>  # install a clawhub bundle
  plugin list              # list installed skills
lobslaw skills             # skills held in the cluster store
  skills list              # what is installed
  skills import <path>     # add one
  skills remove <name>     # take one out
  skills fetch clawhub:<slug> --to file:<path> # retrieve for review
  skills publish --dir <path> --to file:<path> # create a portable release
  skills inspect file:<path> # inspect without connecting to a node
  skills sign file:<path> --key <key> --publisher <name> --to file:<path>
  skills install <file:path|clawhub:slug> --owner user:<id> # preview staged installation
  skills activate-install <id> --owner user:<id> # preview activation
lobslaw learned            # what the agent taught itself
  learned list             # artefacts it wrote for itself
  learned pending          # refinements awaiting a decision
  learned approve <id>     # let a proposal out of PROPOSED
lobslaw review             # native pull request review
  review compare           # diff shadow decisions with a legacy cases file (read-only)
  review history           # list a review responsibility's cutovers and rollbacks (read-only)
lobslaw audit              # the tamper-evident record
  audit query              # read entries
  audit verify             # walk the hash chain
lobslaw policy             # see and undo "always" approvals
lobslaw grants             # see and undo per-conversation approvals
  policy approvals         # list the rules an approval minted
  policy revoke-approvals  # delete them, all or by id
  policy rules             # list every rule this node enforces
lobslaw memory             # read + edit the memory store
lobslaw archive            # export and verify portable knowledge archives
  memory show <id>         # one record in full
  memory list              # list vector + episodic records
  memory forget            # delete records and their consolidations
  memory reembed           # rewrite every vector with the current model (live only)
  memory share <id>...     # make owned records readable cluster-wide (offline)
  memory unshare <id>...   # return shared records to their owner only (offline)
  memory consolidations    # what Dream merged, superseded or left alone (offline)
lobslaw trace              # what a turn did, and what it cost
  trace list               # turns recorded on a node, newest first
  trace <turn-id>          # the spans of one turn
lobslaw identity           # repoint a principal after binding a channel
  identity rebind          # move everything owned by <from> to <to>
lobslaw session            # read conversation transcripts
  session list             # one line per conversation
  session show <id>        # full transcript
  session search <text>    # substring search across transcripts
lobslaw signal             # signal-cli for the Signal channel
  signal link              # link signal-cli to the bot number as a secondary device
lobslaw sandbox-exec       # hidden — used by the sandbox reexec helper
lobslaw sandbox-relay      # hidden — proxy relay inside an isolated tool's network namespace
```

## Global flags

```
--config <path>            # config.toml path (required for run, doctor)
--context <name>           # named cluster from contexts.toml (see below)
--log-level <debug|info|warn|error>
--log-format <text|json>
```

`--context` and `--config` answer different questions. `--config` is the
node's file: where its data lives, which certs it presents, what it binds.
`--context` is the operator's: which remote cluster to talk to and what
credential to present. A laptop administering a cluster needs the second and
should not have the first.

## `lobslaw` (no subcommand)

Runs the node:

```bash
lobslaw --config /etc/lobslaw/config.toml
```

Foreground process. SIGTERM for graceful shutdown, SIGHUP for config reload + cert reload.

`--all` explicitly selects every node function: `memory`, `compute`, `storage`,
`compute-teams` and `ui-web`. It takes precedence over individual function flags
and config `enabled` settings. Without function flags, enabled config sections
select the functions; if none are enabled, the defaults are `memory`, `compute`
and `storage`. Use `--memory --compute --storage` to request that subset explicitly.
Memory and storage imply each other; `--storage` therefore also requires the
configured memory encryption key.

Feature selection does not supply provider credentials, bypass authentication,
activate a new cluster data contract, or add browser assets to a `no_web` build.
Selecting the console with `--all` or `--ui-web` requires `[auth] require_auth = true`;
startup fails if it is absent.
Teams still require the documented contract-2 activation before their services
start. See [Data migrations](data-migrations.md).

## `lobslaw init`

Interactive scaffold — walks through prompts, writes `config.toml`, `.env`, `SOUL.md`,
`data/`, `audit/`, and `certs/`. See [Getting Started → From Source](../getting-started/from-source.md)
for the full walkthrough.

With `--non-interactive`, set `LOBSLAW_INIT_SOUL_PRESET` to `direct` (the default), `warm`, or
`dry-wit`. Existing customized `SOUL.md` files keep their guidance on upgrade; edit the file
directly to change an existing deployment's voice.

## `lobslaw doctor`

Runs every health check. See [Doctor](doctor.md) for the check list.

```bash
lobslaw doctor --config config.toml
```

## `lobslaw cluster ca-init`

```bash
lobslaw cluster ca-init \
  --ca-cert certs/ca.pem \
  --ca-key  certs/ca-key.pem
```

Generates a fresh ed25519 CA. One-time, per cluster.

## `lobslaw cluster sign-node`

```bash
lobslaw cluster sign-node \
  --ca-cert  certs/ca.pem \
  --ca-key   certs/ca-key.pem \
  --node-cert certs/node.pem \
  --node-key  certs/node-key.pem \
  --node-id  $(lobslaw nodeid)
```

Signs a node keypair against the CA. CN = node ID, SAN = `<id>` + `<id>.cluster.local`.

## `lobslaw cluster export-operator`

```bash
lobslaw cluster export-operator alice \
  --ca-cert certs/ca.pem \
  --ca-key  certs/ca-key.pem \
  --out     ./alice
```

Signs a credential for a PERSON rather than a host. CN is the operator's name,
so audit entries say who rather than which machine.

It is deliberately not a node certificate:

- **Client authentication only.** A node cert carries `ServerAuth` too, because
  a node both dials its peers and serves them — which is what made handing one
  to a laptop equivalent to handing over a cluster membership. Nothing can
  serve with an operator cert.
- **`OU=operator`, refused on the raft transport.** ClientAuth alone would
  still permit opening a raft stream, since a peer dials as a client too. The
  server rejects that OU on the peer-only paths, on the streaming interceptor
  as well as the unary one.
- **Shorter-lived by default** — 90 days. A person's credential travels.

Revoking one does not require rotating any node's identity. The command writes
`operator.pem`, `operator-key.pem` and a copy of `ca.pem` into `--out`, and
prints the `contexts.toml` block for them.

> [!WARNING]
> This **exports a private key**, which then has to reach the laptop somehow — and
> must not travel over a chat channel, where it would land in a message store, a
> phone backup, and this cluster's own transcripts.
>
> Prefer [`lobslaw enrol`](#lobslaw-enrol), where the key is generated on the
> laptop and never moves. Use `export-operator` for the **first** operator, who has
> nobody to approve them.
>
> `cluster sign-operator` is the old name; it still works and prints a note.

## `lobslaw enrol`

Getting a credential onto a laptop without moving a private key. Full reasoning
in [Operator credentials and the two CAs](../security/operator-credentials.md).

```bash
# on the laptop, which has no credential yet
lobslaw enrol request --addr node.example.com:9091 \
  --ca-cert ca.pem --name alice --wait 5m
```

Generates ed25519 **locally**, writes `operator-key.pem` mode `0600`, and sends
only a certificate signing request. It prints a fingerprint; read that to
whoever is approving.

```bash
# on a machine that already holds a credential
lobslaw enrol list
lobslaw enrol approve <id> --fingerprint SHA256:a3:9f:...
```

`--fingerprint` is **required to approve** and checked at the server, so a
request that changed between reading it and approving it is refused rather than
approved in place of the one you verified. Denial does not need one — refusing
something you cannot identify is the safe direction.

`--name` issues under a different name from the one requested; both are recorded.

`request` and `status` talk to the node's **enrolment listener**
(`[cluster.mtls] enrol_addr`), which requires no client certificate because the
caller does not have one yet. `list`, `approve` and `deny` use the usual
`--context` / `--addr` flags.

`--ca-cert` is not optional: without it the laptop cannot tell your cluster from
anything else answering on that address.

## `lobslaw context`

Named clusters, so administering a remote cluster does not mean four flags on
every invocation.

```bash
lobslaw context list          # what this machine can reach, and whether the files are there
```

The file lives at `$XDG_CONFIG_HOME/lobslaw/contexts.toml` (falling back to
`~/.config/lobslaw/contexts.toml`); `LOBSLAW_CONTEXTS` overrides the path.

```toml
default = "prod"

[contexts.prod]
addr    = "node1.example.com:9090"
ca_cert = "~/.config/lobslaw/prod/ca.pem"
cert    = "~/.config/lobslaw/prod/operator.pem"
key     = "~/.config/lobslaw/prod/operator-key.pem"

[contexts.staging]
addr    = "staging.example.com:9090"
ca_cert = "~/.config/lobslaw/staging/ca.pem"
cert    = "~/.config/lobslaw/staging/operator.pem"
key     = "~/.config/lobslaw/staging/operator-key.pem"
```

```bash
lobslaw --context staging memory list
LOBSLAW_CONTEXT=prod lobslaw memory list    # for a shell that lives in one cluster
```

`default` is optional. Leaving it out is reasonable when you have both a
staging and a production cluster: a bare command then refuses rather than
picking one.

For a localhost tunnel, pass `--server-name` with the hostname on the node's
certificate. TLS still verifies the certificate chain and that hostname.

**Precedence**, highest first:

1. Explicit `--addr` / `--ca-cert` / `--node-cert` / `--node-key`. Overriding
   one keeps the rest of the context — you do not have to supply all four to
   change the address.
2. The named context (`--context`, `LOBSLAW_CONTEXT`, or `default`).
3. `--config`, reading `[cluster] advertise_addr` and `[cluster.mtls]`.

A context outranks `config.toml` because a `config.toml` found on a laptop is
likelier to be left over from running a node locally than the cluster you meant
to reach.

An unknown context name is an error listing what exists, not a fall back to the
default. The failure worth preventing is a command aimed at staging that lands
on production.

## `lobslaw plugin install <bundle>`

```bash
# ClawHub: same reviewed cluster staging as skills install.
lobslaw plugin install clawhub:gws-workspace@1.0.0 --context home --owner user:alice

# Local plugin directory (separate local-plugin flow).
lobslaw plugin install /path/to/plugin-dir/
```

For ClawHub, preview first and repeat with `--apply --expected-plan <digest>`.
Activation is separate via `skills activate-install`. The old ClawHub `--root`
and `--yes` options are rejected. See [ClawHub](../features/clawhub.md).

## `lobslaw audit`

The tamper-evident record of what the agent was permitted to do.

```bash
lobslaw audit query --context prod --since 24h --action tool:exec
lobslaw audit verify --context prod
```

Both subcommands talk to a **running node** by default. Reading the log only
from the local filesystem made it the record of what *this machine* was
permitted to do — which on a laptop is nothing at all, and an empty audit log
reads as a quiet cluster rather than as the wrong file.

`--offline` is the opt-out, and it is the forensic path: a node that will not
start still has its `audit.jsonl`, and that is exactly when somebody wants to
read it.

```bash
lobslaw audit verify --offline --path /var/lib/lobslaw/audit/audit.jsonl
lobslaw audit query  --offline --config config.toml --actor user:alice
```

**Filters** (both forms): `--actor`, `--action`, `--target`, `--since`,
`--until`, `--limit`. `--since` and `--until` take an RFC3339 instant *or* a
bare duration meaning "ago" — `--since 24h`. A window that ends before it
starts is refused rather than returning nothing, because an empty result from
a backwards window looks exactly like an empty result from a quiet cluster.

**`--sink`** picks `raft` or `local` on a running node. Omitted, `verify`
checks every sink **separately** and names any that breaks — the service
flattens a combined check into one verdict, and "the chain is broken" without
saying which sink is half an answer.

`verify` exits non-zero on a break. It also refuses when *no* sink could be
checked: exiting 0 having verified nothing is the failure this command exists
to catch. A sink the node does not run is reported as unavailable, not as a
broken chain — conflating the two sends somebody looking for tampering that
did not happen.

## `lobslaw grants`

The *conversation* tier of approvals — what "approve for the rest of this
conversation" recorded. Separate from `lobslaw policy` because the two are
stored differently, expire differently, and are keyed differently: a permanent
grant belongs to a **principal**, a conversation grant to a **conversation**.

```bash
lobslaw grants list --context prod
lobslaw grants list --context prod --conversation slack:C0123ABC
lobslaw grants revoke --context prod --conversation slack:C0123ABC --apply
```

`revoke` is a **dry run unless `--apply`**, and naming nothing is refused —
pass ids, or `--conversation`.

These expire on their own (24h by default, `[security] session_grant_ttl`), so
there is no `--offline` form: reading them from a stopped cluster answers a
question about a moment that has already passed.

Revoking grants leaves the transcript alone. That separation is the point —
`/new` does both, and "I regret that approval" is not the same request as
"forget what we discussed".

In a chat, `/grants` shows the same thing for the conversation you are in, and
`/grants revoke` drops them.

## Operator data writes

An operator certificate alone does not change data on a node. A write that goes
through the cluster port needs all three of: an operator certificate, the
`operator` role on that person's `[[user]]` entry, and an explicit allow rule for
the action. Each admitted write is recorded in the audit log. Node certificates
are not subject to these checks, except on the two methods described below.

| Action | Used by |
| --- | --- |
| `memory:store`, `memory:episodic_add` | writing a memory |
| `memory:forget` | `memory forget` |
| `memory:forget:all` | `memory forget` without `--requester`, as well as `memory:forget` |
| `memory:dream`, `memory:reembed`, `memory:set_visibility` | consolidation, re-embedding, sharing a record |
| `identity:rebind` | `identity rebind` |
| `policy:add_rule`, `policy:revoke_approvals`, `policy:revoke_session_grants` | adding rules, revoking approvals and session grants |
| `enrolment:decide` | `enrol approve` and `enrol deny` |
| `skills:import`, `skills:remove`, `skills:activate` | `skills import`, `skills remove`, rolling a version back |
| `storage:add_mount`, `storage:remove_mount` | adding and removing a storage mount |
| `learning:approve`, `learning:decide_revision`, `learning:archive`, `learning:restore`, `learning:rollback` | reviewing learned artefacts |
| `plan:add_commitment`, `plan:cancel_commitment` | adding and cancelling a commitment |
| `soul:tune`, `soul:rollback` | changing and rolling back the soul tuning |

Memory actions apply to `memory:*`, identity to `identity:*`, policy to `policy:*`,
enrolment to `enrolment:*`, skills to `skills:*`, storage to `storage:*`, learning
to `learning:*`, plan to `plan:*` and soul to `soul:*`.
For example:

```toml
[[policy.rules]]
id = "operator-data-writes"
subject = "role:operator"
action = "memory:forget"
resource = "memory:*"
effect = "allow"
priority = 50
```

A forget with no `--requester` reaches every person's memory, so it needs its own
rule for `memory:forget:all` on `memory:*`. Grant it sparingly.

Policy actions match as globs, so a rule with action `memory:*` or `memory:forget*`
also grants `memory:forget:all`. Name actions exactly if you want the unscoped
forget kept separate.

A rule with action `skills:*` also matches the skill sharing actions, but sharing is
evaluated against an owner resource such as `user:alice`, so only a rule whose
resource matches that too would admit them.

Two methods are stricter. `DecideEnrolment` is a person's decision, so a node
certificate is refused outright and an operator certificate still needs the role and
the `enrolment:decide` grant (see
[operator credentials](../security/operator-credentials.md)). `AuditService.Append`
is for nodes only: an operator certificate is refused whatever rules exist.

For an operator certificate the recorded identity comes from the certificate, not
the request: the common name for the skill `imported_by` and the learning
`approved_by` and `decided_by`, and `user:<common name>` for the commitment owner. An imported skill is stored
at the signed tier only when its signature verifies; an unsigned bundle asking for it
is stored at the operator tier.

## `lobslaw policy`

An "always" approval is a permanent widening of what the agent may do — tapped
once, then easy to forget. These are the other half of that feature: without a
way to see and undo the grants, "revocable" is a claim in a doc rather than
something a person can act on.

```bash
lobslaw policy approvals --context prod
lobslaw policy revoke-approvals --context prod approval:abc123 --apply
lobslaw policy revoke-approvals --context prod --all --apply
```

Live by default; `--offline` opens `state.db` directly and needs the node
**stopped**, because bbolt takes an exclusive lock. Both forms print where they
read from — an empty list of grants is indistinguishable from the wrong store
unless the source is on the page.

`revoke-approvals` is a **dry run unless `--apply`** is given, and naming
nothing is not "everything": pass `--all` explicitly, or the command refuses.

**The scope is enforced by the node, not by the CLI.** `RevokeApprovalRules` is
scoped to approval-minted rules on the server, so the guarantee an operator
relies on — that revoking their approvals cannot touch a rule they wrote by
hand — does not depend on which client made the call. There is deliberately no
unscoped delete RPC. A rule that exists but was not minted by an approval is
reported as *refused*; an id that does not exist at all is reported as *not
found*. Those are different mistakes with different fixes.

`policy rules` lists every rule the node enforces, with no provenance filter,
in evaluation order: operator rules, approval-minted rules and anything else
stored, by priority descending then id, followed by the node's in-memory
defaults (shipped and config-derived fallbacks), which apply only when no
stored rule matched, whatever their priority. The live form asks the engine
the node evaluates with, so the listing is the policy in force.

```bash
lobslaw policy rules --context prod
lobslaw policy rules --context prod --subject role:admin
lobslaw policy rules --context prod --created-by seed --json
```

`--subject` matches exactly; `--created-by` matches a prefix of the rule's
provenance: `seed` for the builtin rules a node seeds at startup, `config`
for rules from configuration, `approval:` for approval-minted rules, and empty
for rules an operator wrote. (`lobslaw-builtin-` is the builtin rules' id
prefix, not their `created_by`, so it matches nothing here.) `--offline` reads
`state.db` directly, so it lists stored rules only, by priority; the in-memory
defaults are never written there.

## `lobslaw trace`

```bash
lobslaw trace list --context prod --limit 50
lobslaw trace --context prod <turn-id>
lobslaw trace --offline --config config.toml <turn-id>
```

Traces are **per-node files**, deliberately — R24 kept them out of raft so a
trace never costs a replicated write. That stands. What changed is that you can
now ask a *specific* node, instead of reading whatever directory happens to be
on the machine you are typing on.

**Every answer names the node it came from**, and `--offline` names the
directory. A turn served on another node was traced there, not here, so an
unattributed trace invites exactly the wrong conclusion — and a stale copy on a
laptop reported as the cluster's is the failure this exists to remove.

A node with tracing **off** is reported as such, distinctly from a node that has
served no turns. Both have nothing to show, and only one of them is fixed by
editing config.

The total is the point of the command. A list of spans answers "what happened";
the total answers "why did that cost what it did". A context-carry span
*attributes* cost the LLM spans have already counted, so it is reported as a
share of the total rather than added to it — summing both would roughly double
the turn.

**No span carries message text, tool arguments or tool output.** Names, sizes,
counts, timings and outcomes only. Putting traces on the wire did not relax
that: the conversion is written field by field, so a future field carrying
content would have to be added there on purpose.

## `lobslaw identity`

A person's channel id can change — a new Telegram account, a renamed handle —
and everything they own is keyed by the old one.

```bash
lobslaw identity rebind --context prod tg-@old tg-@new           # dry run
lobslaw identity rebind --context prod tg-@old tg-@new --apply
```

Ids are **bare**, as they appear in `claims.UserID` — `tg-@alice`, not
`user:tg-@alice`. The principal prefix is added where records use it; both
spellings have been written into owner fields over this project's life, and a
migration understanding only one would leave the other behind.

Live by default, and that matters more here than elsewhere: the rewrites go
**through raft**, so every replica sees them. The offline form writes straight
to one `state.db`, and pointing it at a follower's file while the cluster runs
would write ownership no other replica has.

**Dry run unless `--apply`.** It rewrites ownership across seven buckets and
there is no undo. The dry run prints what would move, per bucket, plus any
**conflicts** — records it will not touch and why. User preferences are the
usual one: they are keyed *by* the id, so a rebind would have to merge two
records, and silently picking a winner between two timezones is worse than
saying so.

Re-running is safe. Each rewrite is idempotent — a record already owned by
`<to>` no longer matches `<from>` — which is also the recovery if a rebind
fails partway. It is not atomic across records, so a failure reports **how many
landed** before it stopped; "rebind failed" without a number leaves you unable
to tell a no-op from a half-done move.

## `lobslaw archive`

Export a stopped node or consistent database snapshot into a versioned archive:

```sh
lobslaw archive export --offline --state-db ./state.db \
  --memory-key-ref env:LOBSLAW_MEMORY_KEY \
  --recipient age1... --out knowledge.lobarchive.age
lobslaw archive verify knowledge.lobarchive.age --identity ./backup-key.txt
lobslaw archive inspect knowledge.lobarchive.age --identity ./backup-key.txt
```

The age X25519 recipient encrypts the archive independently of the memory key.
Use `--plaintext` explicitly to omit encryption. Export never overwrites an
existing output file. Inspection verifies the complete archive and prints only
its manifest.

Includes stored memories and summaries, skills and their signed bytes, learned
history, pinned/soul settings, sessions, preferences, schedules and commitments.
Excludes embeddings, credentials, Raft state, worker claims, audit logs and
filesystem attachments. Import rebuilds embeddings with the destination model and writes through Raft.
Live export uses a consistent store transaction. Both live operations require an
operator certificate, a configured operator data role and an explicit policy
grant for `archive:export` or `archive:import` on `memory:*`. Data writes need
their own grants (see [operator data writes](#operator-data-writes)).

```sh
lobslaw archive import knowledge.lobarchive.age --context homelab \
  --identity ./backup-key.txt --owner user:alice=user:alice \
  --source-timezone Europe/London
# Add --apply to write. Repeat the same command to resume an interrupted import.
```

Exact duplicates are skipped; conflicts block writes unless `--keep-existing` is
explicitly selected. Schedules and pending reminders restore paused. Skills and
learned artefacts restore inactive; signed skill bytes remain unchanged.

## `lobslaw backup`

```sh
lobslaw backup create --context homelab --repository ./backups --recipient age1...
lobslaw backup list --repository ./backups
lobslaw backup pin SNAPSHOT_ID --repository ./backups
lobslaw backup restore SNAPSHOT_ID --repository ./backups \
  --identity ./backup-key.txt --context recovered --owner user:alice=user:alice
lobslaw backup prune --repository ./backups --keep-last 10 --keep-within 30d
```

Restore and prune preview by default; `--apply` performs writes or deletion.
Start the recovery node with `[memory] restore_mode = true` to suppress
gateways, scheduling and knowledge seeds. Restore requires an empty knowledge
store, or its own partial restore. Each generation is independently
encrypted and immutable. Retention preserves pinned generations and the union
of the count and age rules. `backup unpin` removes a pin. Use `backup create
--offline` with the same source flags as offline archive export.

The local repository uses a `.lock` directory. After a crash, check that no backup
process remains before removing a stale lock. Incomplete generations without a
completion manifest are ignored. Filesystem attachments and deployment secrets
remain outside this knowledge backup.

### Restoring with changed certificates or identities

A knowledge backup is independent of the source deployment's mTLS certificates.
The recovery deployment can use a new cluster CA, operator CA, node certificates
and memory encryption key. Keep the original **age backup identity**: new mTLS
credentials cannot decrypt an existing backup.

1. Bootstrap the recovery deployment's CAs and node certificates, and obtain an
   operator certificate trusted by its operator CA. See
   [mTLS](../security/mtls.md) and [operator credentials](../security/operator-credentials.md).
   Start the node with `[memory] restore_mode = true` and an empty knowledge store.
2. Configure the recovery operator's data role and grant `archive:import` on
   `memory:*`. Certificates, credentials and policy grants are excluded from the
   backup, so restore cannot supply its own access permissions.
3. Select the recovery context, or pass the destination connection and certificate
   paths explicitly. `--ca-cert` is the destination **cluster CA** used to verify
   the server; `--node-cert` and `--node-key` are the recovery **operator's** client
   credential, despite their flag names.
4. Supply `--owner old=new` for every nonempty data identity. Reissuing a certificate
   alone does not require renaming data owners: use `--owner user:alice=user:alice`
   when the data identity remains the same. If the destination identity changes,
   use its new value and configure the corresponding identity bindings and access.
   Prefixed `owner` values and bare `user_id` values are distinct: if both occur,
   supply both `--owner user:alice=user:alice-new` and `--owner alice=alice-new`.
5. Configure destination trust for archived signed skills before restoring. Their
   signatures must verify against a destination-trusted key during import, even
   if ordinary skill signing policy is off; otherwise restore fails.

For example, preview a restore using new certificates and a renamed owner:

```sh
lobslaw backup restore SNAPSHOT_ID --repository ./backups \
  --identity ./original-backup-key.txt \
  --addr recovered.example:7443 --ca-cert ./recovered/ca.pem \
  --node-cert ./recovered/operator.pem --node-key ./recovered/operator-key.pem \
  --owner user:alice=user:alice-new --owner alice=alice-new \
  --source-timezone Europe/London
```

When connecting through a tunnel, add `--server-name` with a hostname on the
destination server certificate. Repeat the preview command with `--apply` to
restore; use the same owner mappings when resuming an interrupted restore.

After verification, recreate required credentials and grants, review skills and
paused schedules/reminders, and disable restore mode before resuming normal
operation. Signed skill bytes are preserved exactly.

## `lobslaw memory` and `lobslaw session`

### Stable archive sources and conflict selections

`archive export` and `backup create` accept `--source-id` (or the
`LOBSLAW_ARCHIVE_SOURCE_ID` environment variable) to label generations from the
same source. Choose one unique label per stack and keep it stable. Import uses the
archive's label; older archives need an explicit `archive import --source-id` for
alongside behavior. Relabelling an archive with a conflicting source ID is refused.

`archive import --alongside kind/id` creates a separate copy with a durable mapping;
repeat imports reuse it across backup generations. Sessions include their whole
transcript. `--skip kind/id` keeps the destination and omits that source group.
Both flags are repeatable. They are unavailable on `backup restore`, which preserves
existing provenance in an empty destination. Neither flag overwrites data. Changed
or deleted mapped copies remain explicit conflicts; alongside cannot create another
copy to avoid one.

Use `--interactive` to choose replace, alongside, skip or cancel for each conflict.
Messages are grouped under their session. A mapped copy offers replace or skip;
mapped sessions and schedules also offer replace-original. Replace updates the mapped
copy; replace-original retires it and replaces the original group. Repeated imports
never create another alongside copy. EOF and cancel stop before
writing. Without `--apply`, the resolved plan is only a preview.

`--replace kind/id` replaces the selected destination group, including the entire
transcript for a session. Replacement requires a stable source ID and these flags:

```sh
lobslaw archive import knowledge.lobarchive.age --context homelab \
  --identity ./backup-key.txt --source-id local-stack \
  --owner user:alice=user:alice --source-timezone Europe/London \
  --interactive --apply --backup-repository ./backups \
  --backup-identity ./backup-key.txt
```

The CLI exports the destination, encrypts a new generation using the X25519 age
identity, reads it back to verify it, and pins it before applying replacement.
The Raft transaction checks that portable destination contents still match that
backup. Concurrent edits, deletions or transcript appends abort the transaction.
Replacement and other additions in that invocation commit together, subject to
an 8 MiB batch limit; an oversized replacement fails before writing. Retry with
the same source and selections: unchanged imported copies are skipped. Schedules,
reminders and executable skills still follow the normal paused import rules.

To change an earlier alongside decision, use
`--replace-original sessions/ID` or `--replace-original scheduled-tasks/ID`.
This explicitly replaces the original ID, retires its mapped alongside copy,
and retargets the same source mapping in one backup-protected transaction.
It requires the same backup flags as `--replace`. Before retirement, every saved
fingerprint in the alongside group is checked, including transcript messages omitted
from the incoming archive. Edits, deletions and added messages without an import
baseline remain explicit conflicts, even with a fresh backup or `--keep-existing`.
Use skip to keep both groups, ordinary replace to update the mapped copy, or reconcile
the copy with its saved baseline before retrying replace-original. The interactive
prompt clears prior selections and does not offer an already blocked retirement again.

Preview without `--apply`: `removed` lists the destination IDs that will be overwritten
or deleted, including both groups, their messages and retargeted import mappings.
It contains no content. `replaced` lists the selected source groups.
Unchanged retries write nothing.
Ordinary `--replace` continues to update the mapped copy. Other source-reference
conflicts must be resolved explicitly; this option does not overwrite them silently.

### `memory reembed` needs the node UP, unlike the rest

Changing `[compute.embeddings] model` is refused at boot: vectors from
two models are not comparable, so every search would return confidently
wrong results rather than none. The repair is `lobslaw memory reembed`,
which proposes every write through raft so it survives a restart — and
that needs a running node.

Which leaves a loop to break, since the node will not start. Start it
once with the escape hatch, repair, then start normally:

```bash
lobslaw --allow-embedding-model-change --config config.toml   # once
lobslaw memory reembed
lobslaw --config config.toml                                  # normally from here
```

(Running a node is what `lobslaw` does with no subcommand, so the flag
goes on the bare form.)

It is a flag rather than a config key so nobody leaves it on by
accident. Recall is genuinely wrong while it applies — queries are
scored against another model's vectors — which is why it warns.

The older `cmd/backfill-embeddings` writes `state.db` directly and is
for a cluster that will not start at all. Its deletions do not survive
a restart, because the node rebuilds state from its log on boot.

### `memory show`, `list` and `forget` talk to a running node

```bash
lobslaw memory list --context prod --kind episodic --tag meeting
lobslaw memory show --context prod <id>
lobslaw memory forget --context prod --tag scratch --apply
```

Reading the store only from the local filesystem made these the record of what
*this machine* remembers — which on a laptop is nothing, and an empty listing
reads as an empty cluster. Live is the default; `--offline` opens `state.db`
directly and needs the node stopped (see below).

`memory share`, `unshare` and `consolidations` have **no live form yet**. They
still run, and they say so on stderr rather than quietly reading a local
`state.db` that is not the cluster's.

`forget` is a **dry run unless `--apply`**, in both forms. It is irreversible
and it cascades: a consolidation whose sources are deleted is deleted too,
because keeping a summary of removed records leaks the removed content through
the summary's own text and embedding. The dry run names both sets, plus any
requested id that does not exist — for a hand-typed id, "no such record" is
nearly always a typo, and a forget that quietly deletes nothing is the worst
outcome.

`--requester <principal>` runs the forget on somebody's behalf: records that
principal may not read are left alone, and — crucially — they are dropped
*before* the cascade runs, so they cannot pull their consolidations down with
them. Omitting it is the operator's unrestricted view.

Filters: `--kind all|vector|episodic`, `--owner`, `--scope` (vector only),
`--tag` (episodic only), `--unowned`, `--limit`. `--scope` and `--tag` exclude
the other kind outright rather than returning it unfiltered. `--unowned` is not
the same as an empty `--owner`: it selects records belonging to no principal at
all. A truncated listing reports the pre-limit totals, so "20 of 400" never
reads as 400.

### `session list`, `show` and `search` talk to a running node

```bash
lobslaw session list   --context prod --channel telegram
lobslaw session show   --context prod <id>
lobslaw session search --context prod "the pelican brief"
```

Live by default, `--offline` to open `state.db` directly. Read-only in both
forms: forgetting a conversation is a replicated mutation with its own path,
and browsing what was said does not need one that can also delete it.

`search` goes through the same `SearchTranscripts` the agent's `session_search`
tool uses, so what an operator sees is what the model would have found. The
match count reported per conversation is the **total**, which may exceed the
snippets shown — that is what tells a passing mention from a thread about the
thing. An empty search is refused rather than enumerating everything; use
`session list` for that.

### Stop the node first — for the offline path

`--offline` opens the node's `state.db` directly. bbolt takes an **exclusive
file lock**, so a running node makes it fail after a five-second wait with:

```
state.db at /var/lib/lobslaw/data/state.db is locked by another process —
the node is running; stop it first.
```

There is no read-only mode that gets around this. Stop the node, run the
command, start it again.

### Locating the store

The offline path in both groups accepts the same four flags:

```
--config <path>          # reads [cluster] data_dir and [memory.encryption] key_ref
--data-dir <path>        # data dir holding state.db; overrides --config
--state-db <path>        # explicit file path; overrides --data-dir and --config
--memory-key-ref <ref>   # env:VAR | file:/path; overrides the config's key_ref
```

The encryption key is resolved in that order and falls back to
`$LOBSLAW_MEMORY_KEY`. A `.env` next to `config.toml` is loaded first, so
the key that starts the node normally works here without re-exporting it.

Every subcommand also takes `--json` for scripting.

### `lobslaw memory list`

```bash
lobslaw memory list --config config.toml --kind episodic --limit 20
```

Filters: `--kind all|vector|episodic`, `--owner`, `--scope` (vector),
`--tag` (episodic), `--unowned`, `--limit`. Newest first.

Records with no owner are marked `!` and counted in the footer. Ownership is
stamped on every record written since it existed, so an unowned record today
is an anomaly worth chasing rather than a normal state — it belongs to no
principal, and `share` / `unshare` refuse to touch it.

### `lobslaw memory show <id>`

Full field dump for one vector or episodic record, plus the list of
consolidations that name it in their `source_ids` — i.e. exactly what a
`forget` of this record would take down with it. The raw embedding is
reported as a dimension count rather than printed.

### `lobslaw memory forget`

```bash
# dry run — prints what would go
lobslaw memory forget --config config.toml --query "old project"

# actually delete
lobslaw memory forget --config config.toml --query "old project" --apply
```

Filters: `--id` (repeatable), `--query`, `--before` (RFC3339 or `YYYY-MM-DD`),
`--tag` (repeatable). At least one is required — an unfiltered forget matches
every record in the store and is refused.

Forget **cascades**: any consolidation whose `source_ids` intersect the
matched set is swept too. Keeping a summary whose sources were deleted would
leak the deleted content through the summary's own text and embedding, so the
cascade is the point of the operation rather than a side effect. The dry run
reports the matched set and the cascade separately.

### `lobslaw memory share` / `lobslaw memory unshare`

```bash
lobslaw memory share --config config.toml <id> <id> --apply
```

Flips `visibility` between `SHARED` (readable by any authenticated principal)
and `PRIVATE` (readable by the owner). Refuses the whole batch if any id is
unknown or unowned.

### `lobslaw session list` / `show` / `search`

```bash
lobslaw session list --config config.toml
lobslaw session show --config config.toml telegram:-1001234567
lobslaw session search --config config.toml "connection refused"
```

`search` is a substring search over stored transcripts and drives the same
service the agent's `session_search` tool uses, so an operator sees what the
model would have found. Filters: `--channel`, `--user`, `--limit`,
`--snippets`.

`show` prints message text in full; `--truncate N` caps it.

### What is deliberately absent

There is no `memory add`. A memory needs an embedding to be findable and the
CLI has no embedder wired; operator-seeded knowledge is config-declared and
seeded at boot instead.

There is no `session forget`. Deleting a conversation is a replicated
operation and goes through the running node.

## `lobslaw signal link`

Links signal-cli to the bot's Signal number as a secondary device. The number's
primary device stays on a phone you hold, so you can unlink lobslaw from that
phone at any time.

```bash
lobslaw signal link --config config.toml
lobslaw signal link --config config.toml --device-name "home lobslaw"
```

It reads the `type = "signal"` entry in `[[gateway.channels]]`, prepares the
channel's data directory (mode 0700, outside every storage mount, the incoming
directory and `/tmp`), and runs signal-cli confined, reaching only Signal's
hosts. It prints a QR code and a `sgnl://` link: on the phone, open Signal,
then Settings, Linked devices, Link new device, and scan it. When the phone
accepts, it prints the linked number; set that as the channel's `account`. If
the channel already names an `account`, a link that ends on any other number
(someone else scanned the code first) is reported as an error, with how to
unlink it. If linking is interrupted after the code is shown, check Linked
devices on the phone and unlink any stray entry before trying again.

Run it on the node that will hold the data directory, with the channel not
running there: two signal-cli processes on one data directory wait on each
other's locks.

It refuses to run wherever the node would refuse the channel: off Linux,
without Landlock or user and network namespaces, or where `shell_command`
would run without Landlock.

## `lobslaw sandbox-exec`

Hidden subcommand — invoked only by the sandbox reexec helper, never by the operator directly. Reads `LOBSLAW_SANDBOX_POLICY` env, installs NoNewPrivs + Landlock + seccomp, then `execve`s the target. See [Sandbox](../security/sandbox.md).

## `lobslaw data`

Inspect or migrate a stopped node's complete physical data directory. This is
separate from portable `backup restore`. Migration publishes a new directory and
retains the source for rollback.

```sh
lobslaw data inspect --data-dir /srv/lobslaw --legacy-format main-v0
lobslaw data migrate --data-dir /srv/lobslaw --output /srv/lobslaw-upgraded --legacy-format main-v0
```

Use `--memory-key-ref` or the existing configured memory key. Follow
[Data upgrades and recovery](data-migrations.md) for supported historical formats,
coordinated cluster upgrades, restore mode and explicit recovery acknowledgement.

### Cluster upgrade control

Inspect the local member, then send preparation and activation to the leader:

```sh
lobslaw cluster upgrade status --context prod
lobslaw cluster upgrade prepare --context prod --id rollout-1 --target 2 --epoch 0
lobslaw cluster upgrade finalize --context prod --id rollout-1 --target 2 --epoch 0
lobslaw cluster upgrade abort --context prod --id rollout-1 --target 2 --epoch 0
```

Use the actual epoch from status. Changes require an operator certificate and
cluster upgrade policy permission. Configured operators receive separate read/write
fallback grants by default; explicit rules can override them. See [data migrations](./data-migrations.md)
for the initial coordinated transition, quorum and rollback limits.

Transfer leadership to a caught-up configured voter before replacing the leader:

```sh
lobslaw cluster upgrade transfer --context prod --member node-2
```

Remove a retired or failed member (the member itself can be offline):

```sh
lobslaw cluster upgrade remove --context prod --member node-3
```

Transfer leadership away before stopping and removing a leader. Removal requires
`--member`, no prepared upgrade transition, and a reachable majority of the
remaining voters with verified identities. See [cluster membership](cluster-membership.md).

## `lobslaw review compare`

`lobslaw review compare --bot <id> --responsibility <id> --legacy cases.json [--json]`
compares the native shadow decisions of one review responsibility with a file of
cases a legacy reviewer decided. It is read-only. It signs in like `lobslaw login`
(`--token` or `LOBSLAW_LOGIN_TOKEN`) and reaches the gateway with `--url` or the
loopback port in `--config`. Exit status is 0 when every legacy case agrees, 3 when
any disagrees or has no native decision, 2 for bad usage and 1 for any other
failure. The file format and the runbook are in [GitHub](../features/github.md).

## `lobslaw review history`

`lobslaw review history --bot <id> --responsibility <id> [--json]` lists every recorded
mode change of one review responsibility, newest first: the sequence, when, from and to
(`shadow` or `active`), who changed it, the reason and the responsibility revision. It
is read-only and uses the same sign-in and gateway options as `review compare`. Only
the owner of the Hob can read it. Changes made before data contract 14 was activated are
not listed, apart from the latest one, which activation records. Exit status is 0, 2 for
bad usage and 1 for any other failure.

