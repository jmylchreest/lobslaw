<p align="center">
  <img src="web/public/hob/wordmark-hob.webp" width="152" alt="Hob" />
</p>

# Hob — your self-hosted AI workshop

Give a job to your chief of staff, follow the handoffs to specialists, and read the result right in chat. Requests that need your approval wait on **Home**. Finished reports stay in **Files** so you can find them again.

**Hob** is the browser workspace. **Lobslaw** is the engine that runs it and the name you’ll see in the CLI and configuration.

**[Try the workshop](#try-the-workshop)** · **[Run Hob on your own node](#run-hob-on-your-own-node)** · **[Read the architecture](docs/dev/ARCHITECTURE.md)**

![Home in Hob: what needs you, what is new, what is running and what is coming up, below a painted cottage on a lane. Beside it, Bracken’s chat shows work handed to the team, with a summary and a file to download.](docs/images/hob/home.png)

*Home, with the lead’s chat beside it, running with the built-in sample team.*

## Try the workshop

From a checkout, with [Go 1.27+](go.mod) and Node.js 26 or newer:

```sh
npm --prefix web ci
npm --prefix web run build
go run ./cmd/hob-preview -data "$(mktemp -d)"
```

Open [http://127.0.0.1:4185](http://127.0.0.1:4185). In Bracken’s chat, beside Home, click **Try an example**, then **Send**. Open a handoff to read a specialist’s reply, or answer Hazel’s request on **Home**.

The local preview uses sample data and scripted replies. It needs no model, API key, or account setup. See the [workshop guide](web/HEARTH.md) to try report revisions, restricted sharing, and a sample schedule.

## Meet the hobs

| <img src="web/public/hob/portrait-bracken.webp" width="56" alt="" /> | <img src="web/public/hob/portrait-researcher.webp" width="56" alt="" /> | <img src="web/public/hob/portrait-writer.webp" width="56" alt="" /> |
| :--- | :--- | :--- |
| **Bracken · Chief of staff** | **Hazel · Research** | **Quill · Reports** |
| Takes your brief, delegates, and brings the findings back. | Checks sources and asks when a step needs your permission. | Turns findings into something you can read, revise, or share. |

These are the roles in the sample workshop. On your own node, you can add agents and choose their roles, instructions, and tools.

## How work moves through Hob

1. **Start in chat.** Ask your coordinator or message a specialist directly. Handoffs and replies appear inline, so you can see who did what and follow up in the right conversation.
2. **Decide on Home.** When work needs your permission, open the request and review the proposed action before you approve or deny it. Home also shows what has just arrived and what is under way.
3. **Follow it in Jobs.** Each job has a page with what was asked, what has been done, and every delivery.
4. **Keep the result in Files.** Read the report in the browser, download available PDF, CSV, or Markdown files, or ask the author a follow-up about a specific version. Request a revision, compare versions, or share an approved version with a named account.
5. **Set work for later.** Ask for a one-time reminder, schedule a recurring brief, or have a monitor check a configured source. Scheduled work runs on the node without an open browser tab.

![Hob’s full chat. Bracken hands work to the team, then replies with a summary and a Markdown attachment. The list on the left keeps all three hobs and their jobs in reach.](docs/images/hob/chat.png)

*Handoffs, replies and files stay in one conversation.*

![A saved report in Files, with its version picker and buttons to download it, share it, ask its author about it or keep it. The author’s chat is open beside it.](docs/images/hob/report.png)

*Files keeps each report with its versions, downloads and sharing.*

<p align="center">
  <img src="docs/images/hob/phone.png" width="320" alt="Home on a phone: a request with Approve once, Deny and Ask why, a message box, what is new, and a bottom bar with Home, Jobs, Schedules, Files and More." />
</p>

## Run Hob on your own node

Start with the [container setup](docs/user/getting-started/docker-compose.md) or [build from source](docs/user/getting-started/from-source.md). From source, build the web assets before building the `lobslaw` binary (`npm --prefix web ci` and `npm --prefix web run build`). Configure a [model provider](docs/user/configuration/providers.md) and enable teams and Hearth on an authenticated node with local compute and replicated memory. Run one active Hearth gateway.

```toml
[compute-teams]
enabled = true

[ui-web]
enabled = true
hearth = true

[auth]
require_auth = true
```

Follow the [browser sign-in guide](docs/user/CHANNELS.md#browser-console) to enrol an account and sign in. The [Hearth operator notes](web/HEARTH.md#enable-on-a-node) cover monitor allowlists, automatic actions, and workspace storage.

### Under the hood

Lobslaw runs the agents, records durable jobs and approvals, and stores encrypted workspace records through Raft. Cluster nodes communicate over mTLS. Tool calls are checked against policy, and Linux sandboxing isolates supported tools. You choose where inference runs: if you configure a hosted provider, the model requests go to that provider.

[Configuration reference](docs/user/configuration/reference.md) · [Operator guides](docs/user/) · [Developer docs](docs/dev/) · [Roadmap](ROADMAP.md) · [llms.txt](https://docs.gethob.io/llms.txt) · [MIT licence](LICENSE)
