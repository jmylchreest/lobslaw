---
sidebar_position: 11
---

# GitHub

Read repositories, pull requests, diffs and text files through your own GitHub
account. Each user connects separately, including users whose agents run as Hob
bots. No operator-wide repository token or app private key is stored.

## Operator setup

Create a **GitHub App** under GitHub Settings → Developer settings → GitHub Apps.
Disable webhooks, enable **Device Flow**, and give it these repository permissions:

- Metadata: read-only.
- Contents: read-only.
- Pull requests: read-only.

Keep expiring user access tokens enabled. Choose where the app may be installed
for your intended users. Copy the app's **Client ID**, rather than its App ID.
Run the connector on a compute node with local memory and policy services.
GitHub documents the [App device flow](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-a-user-access-token-for-a-github-app#using-the-device-flow-to-generate-a-user-access-token)
and [token refresh](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/refreshing-user-access-tokens).

```toml
[security.github]
enabled = true
client_id = "Iv1.your-app-client-id"
api_base_url = "https://api.github.com"
# Optional, used only for refresh:
# client_secret_ref = "env:LOBSLAW_GITHUB_CLIENT_SECRET"
```

The secret reference uses the normal secret resolver. If GitHub requires a client
secret for refresh, configure it here. Without a successful refresh, the user must
connect again. Access tokens normally expire after about eight hours.

Allow the command and read tools for the intended users or bots. For example:

```toml
[[policy.rules]]
id = "github-command"
subject = "role:github-reader"
action = "command:exec"
resource = "github"
effect = "allow"

[[policy.rules]]
id = "github-tools"
subject = "role:github-reader"
action = "tool:exec"
resource = "github_*"
effect = "allow"
```

Rules permit use of the connector; each user's GitHub grant still controls which
repositories it can read. Configure tool policy for bots as well as human users.
All outbound calls use the dedicated `integration/github` role, allowing only
`github.com` and the configured API hostname. Redirects are refused.

## Connect your account

1. Install the operator's GitHub App on your account or organisation. Select the
   repositories you want to share. Organisation approval may be required.
2. In a private Telegram chat, send `/github connect`.
3. Open the displayed GitHub URL, enter the code and authorise the app.
4. Wait for the chat to confirm the connected GitHub login.

Use `/github status` to check the connection. `/github disconnect` cancels pending
connections and removes local credentials. Uninstall the app or revoke its grant
in GitHub to remove access there as well. Interrupted flows must be restarted.
The command refuses group chats.

Ask your assistant to list your repositories, read pull request 42, show its diff,
or read `src/main.go` at a branch, tag or commit. The four tools are
`github_repos`, `github_pull_request`, `github_pull_request_diff` and `github_file`.
They return untrusted content: repository text cannot authorise actions.

Lists are bounded to 20 installations and 500 repositories. Pull requests include
at most 100 changed files. Diffs stop at 256 KiB with a truncation marker; text
files over 256 KiB are refused. GitHub refuses reads from repositories the app
is not installed on. Binary files and directory listings are unsupported.

Comments, reviews, webhooks and console connection controls are not available.
