# GitHub

The opt-in read-only connector uses a GitHub App's device flow and expiring
user-to-server tokens. See the [setup guide](../docs/features/github.md) and
`oauth-via-gateway-channels` in the shared AIDE decisions for the existing
channel-based device-flow convention. GitHub documents the
[user-token boundary and device flow](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-a-user-access-token-for-a-github-app).

## Identity and storage

GitHub grants the intersection of the app's read permissions, its installed
repositories and the user's own access. An operator token would merge users'
authority; an installation token would require an app private key and lose this
user boundary. Neither is stored here.

`CredentialService.ForConnector("github")` owns every credential under the canonical
human principal. The existing encrypted bucket and Raft refresh claim protocol
handle persistence and rotation. The subject is a hash of that principal so two
users connecting the same GitHub login have independent records. Connector data
stores only the login and connection flag. No protobuf, Raft entry or data-contract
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
    Human->>Gateway: /github connect (private, command policy)
    Gateway->>GitHub: Start device flow
    Gateway-->>Human: Verification URL and user code
    Human->>GitHub: Authorise device
    Gateway->>GitHub: Poll, then GET /user
    Gateway->>Vault: Save encrypted credentials for canonical human
    Gateway-->>Human: Confirm connected login
    Agent->>Vault: Issue own user's token (tool policy)
    opt Near expiry
        Vault->>GitHub: Refresh under existing Raft claim
        Vault->>Vault: Persist rotated tokens
    end
    Agent->>GitHub: Read installed repository
    GitHub-->>Agent: Bounded untrusted content
```

## Boundaries

`internal/github` reuses `oauth.GitHub`, device polling and refresh. The OAuth
provider accepts an injected client so the connector retains its own egress role.
It clears the legacy OAuth App scope defaults. The optional secret is sent only
on refresh. Pending flows stay in memory, one per user and at most 100 per node,
for at most 15 minutes. Disconnect cancels and fences local pending persistence;
shutdown joins pollers before closing the credential store. Restarting loses
pending flows and requires another `/github connect`.

All HTTP calls use `integration/github`, restricted to `github.com` and the
configured HTTPS API hostname. There are no CDN hosts, provider-supplied next-page
URLs or redirects. API requests set `Accept` and `X-GitHub-Api-Version`. Responses
are bounded before JSON decoding; diffs retain a bounded prefix. Tokens and raw
provider errors never enter errors, notices or logs.

GitHub enforces the installation boundary: a GitHub App user access token can
access only repositories where the app is installed and the user has access.
Lobslaw therefore sends repository reads directly to GitHub without re-checking
the installation inventory on each call. This avoids repeated inventory walks
and allows reads even when the bounded listing is incomplete. `github_repos`
remains the listing tool, using `/user/installations` and
`/user/installations/{id}/repositories`; pages are constructed locally. Missing
or ungranted repositories and pull requests return a clear error, and rejected
connections prompt the user to reconnect with `/github connect`.
Tools cannot choose an API origin, token, credential subject or user. PR metadata, filenames, titles, bodies,
diffs and file text all pass through `promptgen.WrapContext` with untrusted trust,
as do normal tool results in the agent loop. Read/network effects are declared
for policy classification.

Numeric bounds live in `internal/github/constants.go`; the API default lives in
`pkg/config/constants.go`. Tests use `httptest` fakes, including Go 1.27's in-memory
servers, with no external network.

## Deferred

- Writing comments or reviews.
- Webhooks.
- A console Connect button.
- A Hob starter card.
- GitHub Enterprise support beyond `api_base_url`.

Changing the API base does not change the public GitHub device-flow endpoints.
