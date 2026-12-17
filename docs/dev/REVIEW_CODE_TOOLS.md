# Review code tools

Issue #774 adds code navigation to pull request review. This slice implements
the checkout in `internal/github/reviewcheckout`. The MCP lifecycle below is the
proposed integration. Slice coverage still requires pinned `github_file` reads.
[Review readiness](REVIEW_READINESS.md)

## Checkout

The GitHub connector uses the review owner's GitHub App connection and the
Hob's repository policy. It looks up the full 40-hex head through
`/git/commits/{sha}`, requires the returned commit SHA to match, then requests
`/tarball/{sha}`. The existing egress client makes one explicit HTTPS request
to `codeload.github.com` using the signed redirect URL, without authorization,
cookies or a referrer. The API token and signed URL stay in process memory,
outside the sandbox, child environment, arguments and filesystem.

The extractor computes Git blob and tree IDs from the tar and compares the
root tree ID with the commit lookup. This verifies archive bytes, paths and
Git modes using Git's SHA-1 object format. The commit-to-tree binding relies on
the authenticated GitHub response. Commit signatures and authorship are
outside this check. A fork head must be accessible by SHA from the scoped PR
repository.

| Budget | Limit |
| --- | --- |
| Compressed download | 32 MiB |
| Decoded tar, including metadata and padding | 128 MiB |
| File payload, including omitted paths | 96 MiB total, 8 MiB per file |
| Archive entries and tree paths | 20,000 each, including implicit directories in the path count |
| Archive path | 1,024 bytes, including the wrapper |
| Elapsed time | 45 seconds total, subject to earlier caller and GitHub client deadlines |

Extraction streams into a private staging directory. It refuses unsafe paths,
all symlinks and hard links, special files, duplicates and Unicode case
collisions. Files use mode `0600` and directories use `0700`. Every `.git`,
`.aide` and `.aideignore` path component is omitted from disk case-insensitively
and still counted and hashed. Only a complete gzip and tar with a matching tree
are published by rename. Cleanup is idempotent and uses `os.Root` within the
caller's dedicated private directory.

Hob runs no Git or LFS clients, hooks, filters, submodules or build steps.
Archive substitutions, omissions, hydrated LFS objects and unrepresented
submodule gitlinks cause a tree mismatch. [GitHub source archives](https://docs.github.com/en/repositories/working-with-files/using-files/downloading-source-code-archives), [Git LFS archive settings](https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/managing-repository-settings/managing-git-lfs-objects-in-archives-of-your-repository)

## Proposed review lifecycle

```mermaid
flowchart LR
    S[Raft review state and claim] --> H[Hob worker on the executing node]
    H --> C[reviewcheckout]
    C --> G[GitHub connector and egress]
    G --> R[GitHub API and archive host]
    C --> T[Private head tree]
    H --> M[Task-scoped MCP client]
    M <-->|stdio| A[Sandboxed aide]
    T --> A
    H --> P[Pinned github_file coverage]
```

```mermaid
sequenceDiagram
    participant W as Review worker
    participant G as GitHub
    participant A as Sandboxed aide
    W->>W: Validate claim, owner, Hob and pinned head
    W->>G: Look up commit tree and stream pinned archive
    W->>W: Verify and publish checkout
    W->>A: Start private MCP session and wait for index
    alt Index ready
        W->>A: Call named read-only tools
        A-->>W: Return untrusted navigation data
    else Code tools unavailable
        W->>W: Record reason and continue review
    end
    W->>W: Measure coverage using pinned github_file reads
    W->>W: Revoke tools, stop aide if started, remove workspace
```

The worker creates the checkout when it starts a claimed review task. Each
attempt, including each slice, keeps its own workspace on the node executing
it. On failover a successor revalidates the claim and rebuilds from the same
SHA if the task resumes. Claim loss, cancel, timeout, completion and approval
waits revoke tools, stop the process group and clean up. Resume after approval
rechecks policy and recreates the workspace as needed. On restart, stop or
reap old children before sweeping matching leftovers under the dedicated
node-local root, before accepting new work. Raft and backups exclude this
scratch state.

Launch the absolute binary directly as
`aide --project-root <tree> mcp`. The [sandbox](SANDBOX.md) must enforce
a private filesystem view, no network or proxy, no host sockets, no execution
of checkout files, and an explicit credential-free environment. Give aide a
fresh private home, scratch space and writable `.aide` state over the read-only
source. Any aide Unix socket stays private. Use `AIDE_FORCE_INIT=1`,
`AIDE_INDEX_NON_VCS=1`, `AIDE_CASCADE_DISABLED=1`,
`AIDE_GRAMMAR_AUTO_DOWNLOAD=0` and `AIDE_CODE_RESPECT_GITIGNORE=0`. Verify the
installed version's config discovery, offline indexing and confinement before
activation. Start with an empty decision store and findings from local indexing.

Admit only `code_outline`, `code_symbols`, `code_read_symbol`, `code_references`,
`code_search`, `findings_list`, `findings_search`, `decision_list` and
`decision_get`. Bind discovery and dispatch to the server-owned owner, Hob,
task, claim attempt and head. Keep the resolver outside the shared MCP
registry and take no workspace selector from model input. Check current tool
policy on every call, including schema pins and approval. Operator-approved
schemas may run without a per-call prompt when policy permits. Validate and
bound arguments and results, confine paths to the tree, and mark tool
metadata, output and errors surfaced to the model as untrusted using the
[MCP wrapper](../../internal/mcp/untrusted.go). Missing aide, unavailable
confinement, unapproved schemas and failed indexing leave code tools
unavailable. Record the reason in the task outcome and continue the review.

Start with one concurrent aide-enabled attempt per node, a 30-second index
budget, a 256 MiB aide memory ceiling and 256 MiB total scratch per attempt,
including the source. These are proposed ceilings pending measurement.
Three simultaneous attempts can use up to 768 MiB of aide memory and 768 MiB
of workspace disk across three nodes, plus one binary per node and Hob's
transient extraction buffers and bounded tree metadata.

## Installing aide

aide is optional and off by default, since many Hobs never review code. Turning
it on installs unchanged binaries from the [aide releases](https://github.com/jmylchreest/aide/releases).
Proposed configuration:

```toml
[code_tools]
enabled      = true
aide_version = "latest"   # or a release such as "v0.2.5"
grammars     = ["yaml", "bash"]
```

`latest` is the default and means the newest stable release, never a
prerelease or snapshot. A release tag pins that version. Hob's settings page
offers the same choice, and a saved value overrides the file, as other live
settings do. Those settings hold integers today, so this needs a text value.

- **One version per cluster.** The leader checks for a new release daily and
  records the chosen tag and each asset's SHA-256 in Raft. Nodes install that
  record, so they do not resolve `latest` separately.
- **Download ahead of use.** Nodes fetch in the background, never during a
  review. Grammars come from the same release as the binary.
- **Check before switching.** Assets must match the release's `checksums.txt`.
  The new version must then start in the sandbox, index a small fixture and
  offer the expected read-only tools with their approved schemas. A changed
  schema waits for approval.
- **Keep the last good version.** A failed download or check leaves the current
  version in use and tells the operator. A running review finishes on the
  version it started with. Each review records the version it used.
- **Use a supplied binary if present.** An image can include aide for clusters
  without access to GitHub. It must match a pinned version.

`checksums.txt` comes from the same release as the binary. It detects a damaged
or substituted download, but not a compromised release. The sandbox limits what
such a release could reach. Operators who want to review each version can pin it.

## Alternatives

A Git mirror or worktree introduces child credential handling and persistent
repository state. Git object or blob walking handles more tree shapes but
requires object parsing or per-file API calls. A shared aide server widens
task access and retains private code longer. A Hob index duplicates aide's
indexing and query logic.

Repositories with links, submodules, transformed archives or fork heads that
the PR repository cannot serve are reviewed without code tools.
