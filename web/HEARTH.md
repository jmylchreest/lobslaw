# Try the Hearth

Build the React console and start the test workshop:

```sh
npm --prefix web ci
npm --prefix web run build
go run ./cmd/hob-preview -data /path/to/private/sample-data
```

Open `http://127.0.0.1:4185`. The test workshop runs the same workspace API, encrypted store, scheduler, report downloads, monitor rules and restricted shares as the console. Its chat uses a scripted example; clock questions read the server clock in the workshop’s configured time zone. Other requests need a configured model. The source buttons change a sample status; preview mode cannot connect to an external host or send notifications. Use a trusted interface for the preview listener.

1. Open **Main chat** with Bracken. Choose **Try an example** and send it. A **Live job** card shows Fern’s and Pip’s steps as they run. Open Fern’s step to message her, then return to Bracken for the summary and linked report. Expand **Job details** to read each step’s result. **Catch me up** summarises what needs you, what finished in the last 24 hours, and what’s underway. Open **Inbox** for requests that need a decision and **Files** for saved attachments.
2. Archive a delivery, go to **All artifacts**, and reopen the report. Ask for a revision, compare versions, approve the version, and grant `reviewer` access. Switch accounts in **Settings** to open the restricted link.
3. Under **Schedules**, create a 30-second sample schedule or use **Run now**. For a monitor, use **Fill sample connection**, test the read, then optionally enable the fix. Save, simulate a failure, and use **Check now**.

The Inbox tab badge and header pill count requests that need you. The Inbox filters show that same **Needs you** count separately from unread deliveries. Hobs use their configured role description across the rail and roster; idle hobs are **Available**, including after a delivery.

![Bracken’s catch-up summarises a pending approval, a finished report, and a queued job.](../docs/static/img/hob/catch-up.png)

Run the workshop browser test after building the web assets:

```sh
go build -o /absolute/path/to/hob-preview ./cmd/hob-preview
npm --prefix web exec -- playwright install chromium
HOB_PREVIEW_BIN=/absolute/path/to/hob-preview npm --prefix web run test:hearth
```

Set `CHROME_BIN` to use an already installed Chromium or Chrome. CI builds the binary and runs this target with Playwright's Chromium.

## Enable on a node

In a live Hob chat, a saved reminder shows **Once**, its due time, and **Cancel**. A recurring routine shows its cadence, next run, and **Pause**. The receipts stay beside the chat request when you reload.

![Bracken’s chat with a one-time stretch reminder and a recurring weekday workshop brief.](../docs/static/img/hob/schedule-receipts.png)

**Today’s brief** in the main chat shows today’s agenda and recent workshop Inbox changes as soon as you open Hob. Connect [Google Calendar](../docs/docs/features/google-calendar.md) and select calendars for the agenda view to populate the calendar section. Times use the workshop timezone. Source links open the event or work record, and the brief offers a next step when one is available.

Dismiss the brief with **×**. It stays hidden in this browser for this workshop until you turn on **Show Today’s brief in chat** in Settings.

An authenticated node with local compute, active teams, and replicated memory can opt in to the Hearth:

```toml
[ui-web]
enabled = true
hearth = true
# Optional: exact, operator-configured source hosts for monitors.
hearth_monitor_hosts = ["api.example.com"]
# Optional: allow fixed POST actions after the account owner saves a rule.
hearth_monitor_writes = false
# Optional: supported form API operation names, declared by the operator.
hearth_monitor_form_reads = []
hearth_monitor_form_writes = []
```

Hearth jobs use the normal bot inbox drain and task approvals. Job inputs support small text and CSV. Report exports support PDF, CSV (section/text records), and Markdown. Agents can also call `post_hob_delivery` to send a note or one small exact PDF/CSV/text attachment per turn. Workspace records are encrypted and committed to Raft; its snapshots include workspace jobs, reports, deliveries, settings and monitor rules. Maintain one active Hearth gateway. The browser console must run beside local compute; a remote console frontend cannot serve Hearth yet.

On startup, an existing experimental `<data_dir>/hearth/workspace.enc` and its key are read for migration. An account is imported only when it has no replicated workspace record. A workspace supports up to 32 MiB of uncompressed state and 1 MiB compressed. Schedule and job history have separate limits; old terminal job rows may be reclaimed without removing reports or deliveries.

Standing briefs save a tested source field and optional automatic action, or queue an investigative job on a match. The current connection form supports HTTPS JSON and allowlisted form actions with header or identifier/secret authentication. Arbitrary API discovery and automatic generation or activation of learned skills are not part of this implementation; the existing learned-review screen stays available. A real WHMCS/model-provider integration needs the operator's configured endpoint and credentials. Only the sample workflow is exercised by the preview.

Live automatic actions also require an operator policy allowing `hearth:monitor:write` on the exact fix URL (suffix `#<action>` for form APIs), evaluated against the current execution claims. Enable the monitor separately with its precise trigger and POST body.
