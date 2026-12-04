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
2. In Hob, open **Settings → Account & device** and choose **Connect GitHub**.
   Alternatively, send `/github connect` in a private Telegram chat.
3. Open the displayed GitHub URL, enter the code and authorise the app.
4. Wait for the console panel or chat to confirm the connected GitHub login.

The console shows your connected login or **Not connected**. It checks the device
flow until GitHub connects, denies the request or the code expires. Choose
**Disconnect** to cancel a pending connection or remove your local credential.
Only your signed-in account can view or change this connection; Hobs use their
owner's connection and cannot start setup themselves. The panel is hidden when
the connector is disabled. The sample workshop shows a disabled preview.

Use `/github status` to check the connection. `/github disconnect` cancels pending
connections and removes local credentials. Uninstall the app or revoke its grant
in GitHub to remove access there as well. Interrupted flows must be restarted.
The command refuses group chats.

Ask your assistant to list your repositories or open pull requests, read pull
request 42, show its diff, or read `src/main.go` at a branch, tag or commit. The
five tools are `github_repos`, `github_pull_requests`, `github_pull_request`,
`github_pull_request_diff` and `github_file`.
They return untrusted content: repository text cannot authorise actions.

`github_pull_requests` requires `owner` and `repo`. Its optional `state` defaults
to `open` and also accepts `closed` or `all`. It returns up to 50 pull requests,
most recently updated first, with each PR's number, title, author login, draft
flag, head SHA, head ref, base ref, `updated_at` and `html_url`. `truncated=true`
means more pull requests exist.

Lists are bounded to 20 installations and 500 repositories. Pull requests include
at most 100 changed files. Diffs stop at 256 KiB with a truncation marker; text
files over 256 KiB are refused. GitHub refuses reads from repositories the app
is not installed on. Binary files and directory listings are unsupported.

## Review a pull request with a Hob

Choose **Code Reviewer** from **Add agent** in the Hob catalog. When the connector
is enabled, its five read tools are available in the tool picker. Connect your
account, create the Hob and send its suggested first task with a PR link.

The starter reads the repository's own rules before reviewing correctness,
security, tests and docs. Findings cite a file and line and stay short. It cannot
run the code or post comments or reviews to GitHub. An owner who has not connected
gets a request to connect rather than access through another user's account.

## Keeping repository content private

Give Hobs that read GitHub no outbound tools: exclude `fetch_url`, `web_search`,
`notify`, and any MCP tools or skills that send data. Prefer the Code Reviewer
starter's GitHub-only tool list. Repository text can contain instructions that
try to send private content elsewhere; only grant tools the reviewer needs.
Provider-side tools are also withheld from restricted Hobs unless their tool
list explicitly names them.

Set `[security].fetch_url_allow_hosts` to the destinations you intend to allow.
Without that setting, `fetch_url` is permissive about destination hosts.

## Checking repositories on a schedule

A Hob can be scheduled to list pull requests with `github_pull_requests`, keep
the last reviewed head SHA per PR in its task checkpoint, and review only new or
updated ones. Give it the repository and a schedule, and have it update the
checkpoint after each completed review. A truncated listing is incomplete.

`watch_create` probes cannot use GitHub tools by design. Their source-reading
tools are limited to `fetch_url`, `web_search` and `current_time` (with
`watch_report` for reporting the result); see the
[scheduler boundaries](../../dev/SCHEDULER.md). Use a scheduled Hob task for
repository checks.

Comments, reviews and webhooks are not available.
