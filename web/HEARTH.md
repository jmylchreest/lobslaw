# Try the Hearth

Build the React console and start the test workshop:

```sh
npm --prefix web ci
npm --prefix web run build
go run ./cmd/hob-preview -data /path/to/private/sample-data
```

Open `http://127.0.0.1:4185`. The test workshop runs the same workspace API, encrypted store, scheduler, report downloads, monitor rules and restricted shares as the console. Its chat uses a scripted example; clock questions read the server clock in the workshop’s configured time zone. Other requests need a configured model. The source buttons change a sample status; preview mode cannot connect to an external host or send notifications. Use a trusted interface for the preview listener.

1. Open **Main chat** with Bracken. Choose **Try an example** and send it. Open Fern’s handoff, message her directly, then return to Bracken to read the combined reply and optional attachment. Open **Inbox** for requests that need a decision and **Files** for saved attachments.
2. Archive a delivery, go to **All artifacts**, and reopen the report. Ask for a revision, compare versions, approve the version, and grant `reviewer` access. Switch accounts in **Settings** to open the restricted link.
3. Under **Schedules**, create a 30-second sample schedule or use **Run now**. For a monitor, use **Fill sample connection**, test the read, then optionally enable the fix. Save, simulate a failure, and use **Check now**.

Run the end-to-end test with `HOB_PREVIEW_BIN=/absolute/path/to/hob-preview node tests/hearth.browser.mjs` from `web/` after building the binary and web assets.

## Enable on a node

An authenticated node with local compute, active teams, and a data directory can opt in to the Hearth:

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

Hearth jobs use the normal bot inbox drain and task approvals. Job inputs support small text and CSV. Report exports support PDF, CSV (section/text records), and Markdown. Agents can also call `post_hob_delivery` to send a note or one small exact PDF/CSV/text attachment per turn. The browser Inbox and library sit on workspace records in `<data_dir>/hearth`; keep one gateway writer for this directory and back up its private encrypted state and key together. Team and execution records retain their existing storage. Hearth state is not replicated or supported on a remote console frontend yet.

Standing briefs save a tested source field and optional automatic action, or queue an investigative job on a match. The current connection form supports HTTPS JSON and allowlisted form actions with header or identifier/secret authentication. Arbitrary API discovery and automatic generation or activation of learned skills are not part of this implementation; the existing learned-review screen stays available. A real WHMCS/model-provider integration needs the operator's configured endpoint and credentials. Only the sample workflow is exercised by the preview.

Live automatic actions also require an operator policy allowing `hearth:monitor:write` on the exact fix URL (suffix `#<action>` for form APIs), evaluated against the current execution claims. Enable the monitor separately with its precise trigger and POST body.
