# GitHub

Read repositories, pull requests, diffs and text files, and approve comments,
reviews and squash merges through your own GitHub
account. Each user connects separately, including users whose agents run as Hob
bots. No operator-wide repository token or app private key is stored.

## Operator setup

Create a **GitHub App** under GitHub Settings → Developer settings → GitHub Apps.
Disable webhooks, enable **Device Flow**, and give it these repository permissions:

- Metadata: read-only.
- Contents: read/write for branch creation, commits and merges; read-only for reads alone.
- Pull requests: read/write for comments and reviews (read-only for reads alone).
- Issues: read/write for issue and PR discussion comments.
- Checks and Commit statuses: read-only for the reviewer reads.

Opening a PR needs Pull requests: read/write, without Contents write. A Reviewer-only deployment keeps
Contents read-only. Accept the permission change on installations and reconnect
users before writing. Existing connections continue to read; writes report that
a reconnect is needed. A permission refusal from GitHub also prompts you to check
app permissions and reconnect.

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
max_diff_bytes = 0 # default 64 KiB; or 4096–1048576 bytes
include = ["jmylchreest/lobslaw", "myorg/*"]
exclude = ["myorg/production-secrets", "my-login/private-notes"]
# Optional and normally unnecessary; used only for refresh:
# client_secret_ref = "env:LOBSLAW_GITHUB_CLIENT_SECRET"
```

Refresh works without a client secret; `client_secret_ref` is optional and
normally unnecessary. If configured, it uses the normal secret resolver and is
sent only on refresh. Without a successful refresh, the user must connect again.
Access tokens normally expire after about eight hours.

Allow the command and intended tools for the intended users or bots. For example:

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

Rules permit use of the connector; repository reads must also pass the node's
GitHub scope and GitHub's access checks. Configure tool policy for bots as well as human users.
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
means more pull requests exist. A missing or null `draft` is omitted and means
unknown; explicit `false` and `true` values are retained. Use this listing for
discovery; readiness still needs current, pinned PR metadata and other evidence.

Lists are bounded to 20 installations and 500 repositories. Pull requests include
at most 100 changed files. Diffs default to a 64 KiB cap with a truncation marker.
Set `security.github.max_diff_bytes` to change the cap in bytes: `0` uses the
default; other values must be between 4096 and 1048576 (4 KiB–1 MiB).
Text files over 256 KiB are refused. Binary files and directory listings are
unsupported.

`github_pull_request_diff` requires `owner`, `repo` and `number`. Its optional
`path` returns only that file's unified diff section, including renames where
either the old or new path matches. Use a relative repository path, as with
`github_file`. An unknown path reports that it was not found in the diff.
The same byte cap applies to whole and per-file diffs.

For large pull requests, list changed files with `github_pull_request` first,
then call `github_pull_request_diff` for each file using `path`. Truncated
results include this guidance; a per-file diff can still exceed the cap.

### Bounded file reads

`github_file` returns at most 200 whole lines and 16 KiB of JSON-encoded content
per call. Optional `start_line` and `end_line` select an inclusive, 1-based range;
without them, the window starts at line 1. Both limits apply even when a larger
range is requested. The upstream file size limit remains 256 KiB.

Credential-shaped spans are redacted across the complete fetched file before
window selection. Each affected line retains a placeholder, preserving original
source line numbers. The byte budget applies to the redacted content.

The result includes `start_line`, `end_line`, `total_lines` and `truncated`.
`truncated=true` means some file content is omitted, including lines before the
requested start. When later lines exist, `next_start_line` identifies the next
window. Empty files have zero start, end and total lines. A single line larger
than the byte budget is refused explicitly; use a targeted PR diff for evidence
instead. No partial line is returned.

Pin `ref` to the full head or base commit SHA when reading review evidence, and
keep that ref when continuing. Read only the windows relevant to the changed
code; do not load a large file window by window into one task. Omitted content
must be reported as missing evidence, never counted as reviewed. These bounds
limit each file result; a long sequence of tool calls can still fill a task's
context. Use separate tasks for independent review slices.


## Repository scope

GitHub App user tokens can read repositories where the app is installed and the
user has access, plus public repositories. Lobslaw checks its own scope on every
call before contacting GitHub. By default, only repositories whose owner matches
the connected user's GitHub login are allowed. The login comes from the stored
connection; missing or unreadable login data requires reconnection.

Use `security.github.include` to allow extra repositories, as in the setup example.
Each entry must be exact `owner/name` or `owner/*`; wildcard owners, partial globs
and empty segments are rejected. `security.github.exclude` uses the same syntax
and always wins over both ownership and `include`. All matching ignores case.
Exclude sensitive repositories, including those owned by the connected
user. A repository must also be reachable through GitHub; these settings do not
grant access there. Public repositories are readable only when owned by the
connected user or included explicitly. `github_repos` lists only repositories
within this scope from the app's installation inventory.

## Review a pull request with a Hob

On **Add a hob**, choose the **Code Reviewer** card. When the connector is
enabled, its Reviewer tools are listed under **Will be able to**. Connect your
account, choose **Welcome Code Reviewer in** and send its suggested first message
with a PR link.

The starter reads the repository's own rules before reviewing correctness,
security, tests and docs. Findings cite a file and line and stay short. It cannot
run the code or merge. When you ask it to post a comment or review, it pauses for
your approval before posting. An owner who has not connected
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

Webhooks are not available.

## Trying native review beside a legacy reviewer

A responsibility tells a Hob which repositories to watch for pull requests, which
profile skill to review against and which rules files to read. It starts in
**shadow** mode. In shadow the Hob looks for open pull requests on a schedule,
decides for each head whether it is ready for review, records that decision and
reviews eligible heads with read-only GitHub tools. It posts nothing: no comment,
review, approval or merge. Your legacy reviewer is unaffected and stays
responsible.

**Active review posting is not implemented yet.** Switching a responsibility to
active is recorded and pauses native discovery, but nothing in lobslaw takes over
the legacy reviewer's work. Until it does, cutover means the native reviewer
stops and the legacy reviewer remains responsible. Do not retire the legacy
trigger on the strength of a cutover.

Your operator must have activated data contract 13 on every node first (see
[data migrations](../../dev/DATA_MIGRATIONS.md)); until then nothing runs. The
examples use a Bearer token for the signed-in account (the one `lobslaw login`
takes) and call the gateway; set `LOBSLAW_URL` to its base address, `BOT` to the
Hob's ID, `TOKEN` to the token and, once you have created a responsibility, `RID` to
its ID. You can only use your own Hobs.

### 1. Run one responsibility in shadow

```
curl -sS -X POST "$LOBSLAW_URL/v1/bots/$BOT/review-responsibilities" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"repositories":["acme/widgets"],"profile_skill":"pr-review","rules_paths":["docs/rules.md"]}'
```

The reply carries the responsibility's `id` (starting `rr-`), `"mode":"shadow"`, its
`revision` and a `schedule` object. `schedule.state` must be `scheduled`; if it is
`missing`, repeat the request as a `PATCH` with `schedule` and `rules_paths`.
Optional members are `own_author_repositories`, `author_include`, `author_exclude`, `required_checks`,
`quiet_period`, `follow_up_timeout`, `stack_policy` and `slice_policy`. A
repository with more than 50 open pull requests cannot be discovered this way.

By default, a Hob holds pull requests authored by the GitHub login connected to it.
To let it review your own pull requests in shadow mode, set
`"own_author_repositories":["acme/widgets"]` on create or PATCH. Use exact
`owner/name` entries from the responsibility's `repositories`. A PATCH requires
the current `revision`. Set `own_author_repositories` to `[]` to restore the hold
in every repository.

After a firing, `GET .../review-responsibilities/<id>` shows `schedule.last_outcome`
and `schedule.last_error`.

### 2. Read the decisions

Each evaluation of a head is kept, newest 200 per responsibility:

```
curl -sS "$LOBSLAW_URL/v1/bots/$BOT/review-responsibilities/$RID/decisions" \
  -H "Authorization: Bearer $TOKEN"
```

Each entry gives the repository, pull request, head and base SHAs, `eligible`, the
`holds`, `releases` and `unknown` reasons, the time, the responsibility revision and
the profile skill and version. Newest first, then repository, PR and head. A hold
is a reason not to review that head yet (`quiet_period`, `draft`, `checks_failing`
and so on). Only a head with no holds and no unknown evidence is eligible. Missing,
truncated or stale evidence is always a hold.

### 3. Compare with the legacy reviewer

Write down what the legacy reviewer decided for a sample of heads. The file is JSON:

```
{"cases":[
  {"repo":"acme/widgets","pr":12,"head":"<full 40-character SHA>","expect":"eligible"},
  {"repo":"acme/widgets","pr":14,"head":"<full 40-character SHA>","expect":"checks"}
]}
```

`expect` is `eligible` or the group of the reason the legacy reviewer held the head
back:

| `expect` | Native hold reasons it covers |
|---|---|
| `eligible` | none: the head was ready for review |
| `not_open` | `not_open` |
| `draft` | `draft`, `draft_unknown` |
| `own_author` | `own_author` |
| `stacked` | `stacked_base` |
| `quiet` | `not_observed`, `quiet_period` |
| `reviewed` | `reviewed_head` |
| `follow_up` | `awaiting_author`, `ambiguous_reply`, `negative_reply` |
| `checks` | `checks_pending`, `checks_failing`, `cancelled_unsuperseded` |
| `evidence` | `unknown_evidence`, `truncated`, `stale_snapshot` |

An optional `note` is allowed for your own records and is never read or shown;
free text is ignored. Any other member, a repeated member name or a repeated case
is refused. The file is limited to 1 MiB and 5,000 cases, and every repository,
pull request number and SHA is checked. Then run:

```
lobslaw review compare --bot "$BOT" --responsibility "$RID" --legacy cases.json \
  --url "$LOBSLAW_URL" --token "$TOKEN"
```

Use `--config` instead of `--url` to reach the gateway on this machine, and
`LOBSLAW_LOGIN_TOKEN` instead of `--token`. A remote `--url` must be `https`, so the
token is never sent in clear text. `--json` prints one line of JSON in place of the
table. Nothing is written anywhere.

For each head the report says:

- `agree`: the legacy class is one of the native decision's classes. A head with
  several holds agrees with any of their groups. A head that was eligible at some
  retained evaluation and then reviewed agrees with both `eligible` and `reviewed`.
- `disagree`: native decided something else. The newest evaluation counts, so a
  later hold such as failing checks is what the report shows.
- `legacy_only`: the legacy file lists a head the native log has no decision for
  (the pull request is out of scope, not yet seen, or the oldest decisions were
  pruned).
- `native_only`: native decided a head the legacy file does not list. This is
  reported for information.

The command exits 0 when every legacy case agrees, 3 when any case disagrees or is
`legacy_only`, 2 for a usage error and 1 for any other failure, such as a missing
responsibility, a refused account or a bad file. Native-only cases do not fail the
run. Treat a disagreement as something to explain, not to ignore.

### 4. Cut over one named responsibility

Only after the comparison agrees on enough real heads. Read the current
`revision`, then record the cutover:

```
curl -sS -X POST "$LOBSLAW_URL/v1/bots/$BOT/review-responsibilities/$RID/mode" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"mode":"active","reason":"shadow agreed with legacy on 40 heads","revision":3}'
```

This records who changed the mode, when and why, changes nothing else, and pauses
the responsibility's discovery schedule. Today that is all it does: the shadow
reviewer refuses an active responsibility, nothing is reviewed or posted, and the
legacy reviewer is still the only one working. Read the mode back with a plain
`GET .../review-responsibilities/$RID`: `mode` is `active`, `mode_changed_by`,
`mode_changed_at` and `mode_reason` are set, and `schedule.state` is `paused`. A
stale `revision` is refused with 409.

### 5. Roll back

```
curl -sS -X POST "$LOBSLAW_URL/v1/bots/$BOT/review-responsibilities/$RID/mode" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"mode":"shadow","reason":"rollback: reason here","revision":4}'
```

Rollback returns the responsibility to shadow and resumes discovery from now. Read
it back the same way: `mode` is `shadow` and `schedule.state` is `scheduled`. The
record holds the latest mode change; once data contract 14 is active,
`lobslaw review history --bot $BOT --responsibility $RID` lists every cutover and
rollback. To stop a responsibility entirely,
`DELETE .../review-responsibilities/$RID?revision=N`, which removes its schedule
first.

### Retiring the legacy trigger

That happens outside lobslaw, in whatever runs the legacy reviewer, and only after
a recorded cutover of the responsibility that replaces it. Because active review
posting does not exist yet, the legacy reviewer must keep running for now.

## Reviewer evidence and write roles

`github_pull_request` includes the author (`user.login`), draft state, current
`requested_reviewers`, creation/update timestamps and the base repository's name
and default branch, alongside the pinned head/base and changed files. At most 100
requested reviewers are accepted; an oversized response is refused. A missing or
null draft field is omitted from the result and means unknown; explicit `false`
and `true` values are retained. Do not treat an absent draft field as non-draft.

Reviews retain `submitted_at`; discussion and inline comments retain `created_at`
and `updated_at`; check runs retain `started_at` and `completed_at`; commit statuses
retain `created_at` and `updated_at`. Missing timestamps are omitted, not filled
with the current time. Consumers must treat them as unknown.

These are source facts, not readiness decisions. A PR's `updated_at` is not a push
time or a persisted first-seen observation. A current reviewer assignment does
not prove when an author re-requested review. Compare complete, correctly scoped
sources before ordering events or declaring a head ready. Truncated sources
remain incomplete evidence. Durable review history and readiness policy require
separate state and checks; a comment or successful check cannot grant authority.


The additional reads are `github_check_runs` and `github_combined_status` (give
`owner`, `repo`, `ref`), `github_pull_request_commits`,
`github_pull_request_reviews` and `github_pull_request_comments` (give `owner`,
`repo`, `number`), and `github_compare` (give `owner`, `repo`, `base`, `head`).
They return at most 100 items per list with explicit truncation; PR comments
include up to 100 discussion and 100 inline comments. Compare includes commit
metadata and up to 100 changed filenames, without patches. These reads carry the
same untrusted-content and repository-scope protections as PR text and diffs.

`github_pull_request_timeline` (give `owner`, `repo`, `number`) reads the newest
100 timeline events of a PR, oldest first within that window, and keeps review
requests and removals, ready for review, conversion to draft, force pushes and
commits. Each has the actor, the requested reviewer or team, who made a review
request (`review_requester`), the commit SHA where there is one, and GitHub's
stable event identity (`id` and `node_id`) where it sends one, so repeated reads
of the same event can be matched and two same-second requests told apart. Committed
entries have a `node_id` but no `id`. `created_at` is always a GitHub event time and
is empty for commits. A commit's `commit_date` is commit metadata (the committer
date), not the time it was pushed: a commit can be older than the PR or than a
re-request. An ordinary push therefore has no known time, and only a force push
(`head_ref_force_pushed`, with its `created_at`) is a dated push. Other event types are only counted in `omitted`. A
missing or null time is left out and means unknown. For a long timeline it makes at
most three requests, so `truncated=true` with `oldest_omitted=true` means the
oldest events were left out. `truncated=true` without it means newer events could
not be read. Either way the result is incomplete evidence and the absence of an
event proves nothing. This is source data for ordering re-requests and pushes; it
does not decide readiness.

Assign a named role by selecting its tools in the Hob's existing tools picker:

| Role | Tools to select | Repository scope |
|---|---|---|
| Reviewer | All twelve GitHub reads, `github_comment`, `github_review` | Node ownership/include/exclude, optionally narrowed by caller policy |
| Maintainer | All twelve GitHub reads, `github_merge` | The same scope, plus its merge policy |
| Engineer | All twelve GitHub reads, `github_create_branch`, `github_commit`, `github_open_pull_request` | The same repository scope; commits only on its own unprotected branch |

Tools outside the list are hidden and refused if called. An empty Hob tools list
does not grant GitHub writes. Use explicit lists rather than `github_*` when
defining role permissions, so future tools are not granted implicitly.

To narrow one bot to one repository, add ordinary policy rules such as:

```toml
[[policy.rules]]
id = "reviewer-repository"
subject = "user:bot:reviewer"
action = "github:repository"
resource = "myorg/project"
effect = "allow"
priority = 20

[[policy.rules]]
id = "reviewer-other-repositories"
subject = "user:bot:reviewer"
action = "github:repository"
resource = "*"
effect = "deny"
priority = 10
```

Higher-priority deny rules can exclude individual repositories. These rules also
apply to reads and inventory. They never widen `security.github` scope or GitHub's
authority. Without a matching repository rule, the existing node scope applies.

`github_comment` takes a `body` and issue or PR `number`. `github_review` takes
`event` (COMMENT, APPROVE or REQUEST_CHANGES), a body for COMMENT/REQUEST_CHANGES,
and optional inline `comments`. Each inline comment has `path`, `line`, `side`
(LEFT or RIGHT) and `body`; inline reviews also need the full reviewed `commit_id`.
Requests are limited to 64 KiB, with at most 50 inline comments.

`github_merge` takes `expected_head_sha` and a `decision` explaining why the PR
should merge. The decision is recorded before dispatch. Only squash merges are
supported; if the head changes, nothing merges and you must review the new head.

The **Code Engineer** starter selects the Engineer tools. It prepares changes
for review, asks for approval of each write and cannot merge or submit reviews.
All three tools require `owner` and `repo`:

| Tool | Other parameters | Returns |
|---|---|---|
| `github_create_branch` | `branch` suffix, full 40-hex `base_sha` | Full `branch`, `sha` |
| `github_commit` | Full `branch`, full `expected_head_sha`, `message`, `files` | `branch`, new commit `sha` |
| `github_open_pull_request` | Full `branch`, `base`, full `expected_head_sha`, `title`, `body` | PR `number`, `html_url` |

Creation adds `hob/<bot id>/` for a Hob or `hob/_user/<user id>/` for its human caller.
Letters, digits and hyphens in IDs stay as written; other UTF-8 bytes become
`_` followed by two lowercase hex digits, including underscores themselves.
Use only a suffix such as `fix-login` when creating, then use the returned full
branch in commit and PR calls. You can write only under your own prefix.
Full names are limited to 255 bytes. Names with `..`, `@{`, control characters,
spaces or `~^:?*[\` are refused, as are leading `/` or `-`, trailing `.` or `/`,
empty or dot-prefixed components and components ending in `.lock`.

`files` is an array of `{ "path": "src/file.go", "content": "full text" }`
or `{ "path": "old.txt", "delete": true }`. Each call permits 1–50 files,
at most 4096 bytes per path and 64 KiB total for paths and content. Paths must
be unique and relative, without `.git`, `.` or `..` components, empty components,
backslashes, colons or control characters. Content must be UTF-8 text; tabs and
line breaks are accepted, binary control characters are refused. Empty content
creates an empty file. Each encoded request must also fit within 64 KiB.

Commits refuse default branches, protected branches and stale heads before any
write. They preserve the parent tree, apply the requested files as regular files,
and use the expected head as their sole parent. The branch is checked again
before updating, always without force. PR creation checks the head and an
existing base branch, then uses GitHub's defaults for draft and maintainer access.
GitHub provides no atomic expected-head guard on ref updates or PR creation, so
a concurrent push after the final check can still race. Divergent ref updates
are refused; inspect the resulting head and PR if another writer is active.

Every write asks first, including after reading PR text and when a Hob has
`exposed_actions=off`. Approve once for the exact prepared call. Ordinary tool
policy, conversation grants and repository text cannot waive this approval.
The prompt shows every field in full, so a write needing approval is refused if
any field, such as the body, inline comments or complete files array, is over
4 KiB. Split file changes into smaller approved commits when needed.
An operator can permit unattended writes only with an exact bot, action and
repository rule, for example `subject = "user:bot:reviewer"`,
`action = "github:comment"`, `resource = "myorg/project"`, `effect = "allow"`.
An exposed bot set to `deny` still refuses; flagged delegated work still asks.
Keep the bot's tools and repository scope narrow when adding such a rule.

Writes appear as the connected GitHub login, including writes from a Hob. GitHub
refuses approving your own PR: to review as another account, another lobslaw user
must connect that account and run their own Hob. Tokens stay sealed on the node
and are never tool output. Write audit entries identify the user or bot,
repository, issue/PR number, action and resulting ID. If an outcome is uncertain,
inspect GitHub before retrying.

Service identities and direct write REST calls are not included; they depend on
#642. App-bot identity is awaiting a maintainer decision. No app private key is
stored.
