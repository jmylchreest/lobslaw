# GitHub

The opt-in connector uses a GitHub App's device flow and expiring
user-to-server tokens. See the [setup guide](../user/features/github.md) and
`oauth-via-gateway-channels` in the shared AIDE decisions for the existing
channel-based device-flow convention. GitHub documents the
[user-token boundary and device flow](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-a-user-access-token-for-a-github-app).

## Identity and storage

GitHub App user tokens can read repositories where the app is installed and the
user has access, plus public repositories. Lobslaw applies its own repository
scope before contacting GitHub. An operator token would merge users'
authority; an installation token would require an app private key and lose this
user boundary. Neither is stored here.

`CredentialService.ForConnector("github")` owns every credential under the canonical
human principal. The existing encrypted bucket and Raft refresh claim protocol
handle persistence and rotation. The subject is a hash of that principal so two
users connecting the same GitHub login have independent records. Connector data
stores the login, connection flag and a write-access marker. No protobuf, Raft entry or data-contract
change is needed.

GitHub Apps do not request OAuth scopes. The stored `github:read` scope is an
internal connector capability marker for the existing credential-issuance ACL;
it is never requested from GitHub and grants no repository access there.
Legacy skill credential APIs cannot retrieve connector tokens.

Tools use the turn's identity. For a turn running as its own Hob bot, credential
lookup uses the trusted `BotOwner` human principal; tool policy still evaluates
the bot's original identity. Human turns never substitute another owner. Account
setup and disconnection are absent from tools and refuse bot identities. Shared
conversations cannot use this connector.

```mermaid
sequenceDiagram
    participant Human
    participant Gateway
    participant GitHub
    participant Vault as Connector credentials / Raft
    participant Agent as Agent or owned Hob bot
    Human->>GitHub: Install app on selected repositories
    Human->>Gateway: Console Connect GitHub or /github connect (private, command policy)
    Gateway->>GitHub: Start device flow
    Gateway-->>Human: Verification URL and user code
    Human->>GitHub: Authorise device
    Gateway->>GitHub: Poll, then GET /user
    Gateway->>Vault: Save encrypted credentials for canonical human
    Gateway-->>Human: Status poll or chat confirms connected login
    Agent->>Vault: Read stored GitHub login and check node scope
    Agent->>Vault: Issue own user's token (tool policy)
    opt Near expiry
        Vault->>GitHub: Refresh under existing Raft claim
        Vault->>Vault: Persist rotated tokens
    end
    Agent->>GitHub: Read allowed repository
    GitHub-->>Agent: Bounded untrusted content
    Agent->>Agent: Check tool allowlist, repository policy and write policy
    alt No exact bot/repository/action allow
        Agent-->>Human: Pause prepared call for once approval
        Human->>Agent: Approve exact prepared call
    end
    Agent->>Vault: Record caller, action, repository, number and merge decision in audit
    Agent->>GitHub: Comment / review / squash merge with expected SHA
    GitHub-->>Agent: Resulting ID or merged SHA
    Agent->>Vault: Audit outcome and resulting ID
```

## Boundaries

`internal/github` reuses `oauth.GitHub`, device polling and refresh. The OAuth
provider accepts an injected client so the connector retains its own egress role.
It clears the legacy OAuth App scope defaults. Refresh works without a client
secret, which is normally unnecessary. The optional secret is sent only on
refresh. Flows and their terminal results stay in memory, one per user and at
most 100 entries per node. A flow lasts at most 15 minutes; a terminal result is
retained for another 15 minutes so console polling can observe denial or expiry.
`Begin` sweeps expired terminal results only when the table is full, so the
service lock is normally held for a single entry.
Disconnect cancels and fences local pending persistence; shutdown joins pollers
before closing the credential store. Restarting loses pending flows and requires
another connection attempt.

All HTTP calls use `integration/github`, restricted to `github.com` and the
configured HTTPS API hostname. There are no CDN hosts, provider-supplied next-page
URLs or redirects. API requests set `Accept` and `X-GitHub-Api-Version`. Responses
are bounded before JSON decoding; diffs retain a bounded prefix. Tokens and raw
provider errors never enter errors, notices or logs.

Every repository tool checks the node's scope in `repository()` before issuing a
token or contacting GitHub. By default, only repositories owned by the connected
GitHub login are allowed. The login comes from encrypted credential
`ConnectorData`, never model arguments or the local user identity. Missing or
unreadable login data fails closed and requires reconnection.

`security.github.include` adds exact `owner/name` or `owner/*` patterns;
`security.github.exclude` uses the same syntax and always wins. Matching is
case-insensitive. Config validation rejects empty segments, wildcard owners and
partial globs. For example:

```toml
[security.github]
enabled = true
client_id = "Iv1.your-app-client-id"
include = ["jmylchreest/lobslaw", "myorg/*"]
exclude = ["myorg/production-secrets", "my-login/private-notes"]
```

Exclude sensitive repositories even when they are owned by the connected user.
Passing the node scope does not grant GitHub access: GitHub must also permit the
read. Public repositories require the same scope check as private repositories.
Repository reads do not walk the installation inventory, so they still work
when the bounded listing is incomplete. `github_repos` uses
`/user/installations` and `/user/installations/{id}/repositories`, with locally
constructed pages, then filters out every repository outside the node scope.
Installations on accounts the scope can never admit (not the connected login,
no `include` pattern for that owner, or excluded with `owner/*`) are skipped
before their repositories are fetched, so a default scope costs two requests.
The worst case, with `include` covering many owners, is 101 requests: the
installation list, then up to five pages for each of 20 installations, stopping
once 500 repositories are collected. Per-repository tools never walk the
inventory.
Missing or ungranted resources report repository, pull request or file errors
according to the call. Rejected connections prompt reconnection with
`/github connect`.
Tools cannot choose an API origin, token, credential subject or user. PR metadata, filenames, titles, bodies,
diffs and file text all pass through `promptgen.WrapContext` with untrusted trust,
as do normal tool results in the agent loop. Read/network effects are declared
for policy classification.

Numeric bounds live in `internal/github/constants.go`; the API default lives in
`pkg/config/constants.go`. Tests use `httptest` fakes, including Go 1.27's in-memory
servers, with no external network.

## Console and Hob

The local console mounts `/v1/github`: GET returns `Status`, POST calls `Begin`
and returns only `ConnectInfo` (verification URL and user code), and DELETE calls
`Disconnect` and returns 204. A disabled or unwired connector returns 404.
The gateway uses the existing cookie/JWT authentication and cookie CSRF check.
It refuses anonymous, bot and shared turn identities before dispatch. No owner,
subject or credential selector is accepted from the request.

Node wiring supplies a narrow callback, following the calendar management API.
Both this callback and `/github` share `githubManagementContext`, which derives
the canonical human principal and evaluates `command:exec` on `github`. Both call
the same connector service; direct callback calls repeat the identity and policy
checks. Responses carry `Cache-Control: private, no-store`. There is no new
protobuf, Raft payload or persisted credential format, and no remote-console RPC
for these endpoints. Hearth already requires a local authenticated console.

`Status.flow` reports pending, connected, denied, expired or failed from the
in-memory flow entry. It is absent when there is no recent flow. Credential data
still contains the login, connection flag and write-access marker. Disconnect clears the entry
and fences local pending persistence. The browser polls while pending, clears the code
when the flow ends, offers status retry on read failures, and aborts requests on
unmount. A 404 hides the panel; sample mode renders a static disabled panel and
makes no connector calls.

`wireGitHub` registers the GitHub builtins and their tool definitions in the same
registry exposed by `/v1/tools` and `api.tools()`. The Code Reviewer starter
selects the Reviewer role tools and leaves its PR-link task as an unsent draft.
Normal Hob turn identity supplies the bot record's trusted `BotOwner`;
`credentialContext` substitutes that principal only for credential issuance,
leaving the executor's bot policy identity intact. The integration test runs a
named Hob turn through the real bot resolver, executor, connector and encrypted
`ForConnector("github")` store against fake GitHub, then checks that an
unconnected owner cannot reuse the connected owner's token.

## Known limitations

Disconnect fences pending authorisation only within the service instance handling
it. A flow pending on node A can still save credentials after a disconnect on
node B; concurrent flows on different nodes can also overwrite newer connections.
Revoke the grant in GitHub to remove provider access. Pending flows are local, so
status on another node does not report or cancel them.

A correct cluster fence needs a durable per-owner connection generation. Beginning
an authorisation must capture it; disconnect must advance it even when no
credential exists. Completion must atomically compare the captured generation and
write the encrypted credential, so no stale completion can recreate a connection.
Newer authorisation attempts must also supersede older attempts across nodes.

The existing replicated stores cannot express that atomic operation under the
current contract. `IntegrationStateStore.Save` performs CAS on one expiring state
record, separately from the credential write. Checking it before `Put` leaves a
race between the check and persistence; using a lease does not fence a delayed
write after takeover. Credential `Put` is unconditional, while credential `CLAIM`
requires an existing record and preserves its generation, owner and connector.
Deletion removes the generation, so a missing record cannot distinguish a first
connection from a cancelled one. The generation must survive disconnect and be
checked in the same replicated transaction as credential installation. That needs
a change to the replicated write contract and is deferred here.

The connector refuses shared conversations, and one-off commitments and watches
now keep that restriction when they fire. Delegation (`ask_bot`, `tell_bot`,
inbox and tasks), recurring schedules and task continuations still run private,
and connector-derived text loses its provenance once it is summarised, delegated
or ingested. Calendar shares both gaps. They are tracked in #533.

## Deferred

- Engineer branch, commit and PR actions (PR 2 of #643).
- Service-identity REST actions (PR 3, blocked on #642).
- App-bot identity: pending maintainer decision; no app private key or installation token.
- Webhooks.
- A built-in poller that compares head SHAs without a model turn and wakes the
  Hob only on change.
- A `github:` skill source.
- GitHub Enterprise Server login hosts; device endpoints are fixed to
  `github.com` today, even with a different `api_base_url`.

Changing the API base does not change the public GitHub device-flow endpoints.

## Reviewer reads and irreversible writes (#643, PR 1)

New reads are `github_check_runs`, `github_combined_status`,
`github_pull_request_commits`, `github_pull_request_reviews`,
`github_pull_request_comments` (discussion and inline comments) and `github_compare`.
Lists take one locally constructed page of at most `MaxReviewItems` (100), with
explicit truncation from Link headers and provider totals. Comments have a separate
bound per list. Compare returns commit metadata and changed files, without patches;
files are capped at `MaxChangedFiles`. All bodies are bounded by `responseLimit`
before decoding. References are escaped as path segments. Every result uses the
existing untrusted wrapper and exposure tracking.

`github_comment`, `github_review` and `github_merge` declare write/network effects
and irreversible risk. The executor recognises only these builtin dispatch paths
and reuses #559's prepared-call continuation and one-shot approval. Approval runs
after hooks and ordinary tool policy; a hard denial always wins. Every call asks,
even with `exposed_actions=off` or a conversation grant. An unattended exception
requires a winning policy allow with the exact subject `user:bot:<id>`, action
`github:comment`, `github:review` or `github:merge`, and lowercase repository
`owner/name`. Wildcard, role and human grants do not qualify. Exposure mode `deny`
and flagged delegated work remain stricter. Prepared approvals cover one invocation,
including its effective arguments; they do not approve another write in the turn.
The seed is tool-level allow because this separate gate always asks; seeding a
tool-level confirmation would ask twice and prevent the narrow policy exception.

Roles are named tool sets (`tools.GitHubRoleTools`), applied using the existing
bot tools allowlist. Reviewer has all reads, comment and review. Maintainer has
all reads and merge. Engineer currently has reads only; its branch restrictions
and write tools belong to PR 2. GitHub writes are withheld at advertisement and
dispatch when a bot's tools list is empty: an implicit node default is no grant.
The Code Reviewer starter selects the Reviewer set; existing Hobs keep their lists.

Node ownership/include/exclude scope is unchanged and also gates writes.
Optional `github:repository` policy rules further narrow any caller's scope; use
higher-priority includes above a lower-priority deny-all, with exclusions above
both. No matching rule preserves node scope. A denied repository is omitted from
inventory and refused by direct reads and writes before token issuance. This uses
ordinary policy records, without another role registry or configuration section.

Reviews submit COMMENT, APPROVE or REQUEST_CHANGES directly (never a pending draft).
Inline comments require the full reviewed `commit_id`, relative path, positive
line, LEFT/RIGHT side and body. GitHub validates membership in that commit's diff.
Writes are bounded to `MaxWriteBytes` (64 KiB encoded request); inline comments are
also capped at `MaxInlineComments` (50). Merge requires a full expected head SHA and
a nonempty bounded `decision`. It checks the current head first and sends the same
SHA in the squash merge request, so GitHub atomically refuses a concurrent push.

Successful new device connections set `write_access` in encrypted ConnectorData.
Absent markers on existing connections keep reads working and refuse writes with
reconnection guidance. This marker records reconnection with this connector
version, not a claim about GitHub permission grants: GitHub still enforces app and
installation permissions, and write 401/403 responses explain permissions and
reconnection. Refresh retains ConnectorData and the internal `github:read`
credential-issuance marker; it cannot upgrade an old connection to write access.

The service requires an audit callback before dispatch. The node supplies the
existing audit log; at least one configured sink is required. A pre-dispatch entry records canonical caller, action and
`owner/repo#number`; merge also records its expected SHA and decision. A successful
outcome entry stores the provider ID (or merge SHA) in `ResultHash`. Comment/review
bodies and tokens are absent from audit. Failed or ambiguous requests are never
automatically retried. Completion audit uses a bounded context independent of
request cancellation; audit failures after dispatch explicitly report uncertainty.
Both writes and reads use only the caller/owner's sealed connection. There is no
direct service REST endpoint in this PR.
