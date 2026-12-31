# Try the Hearth

Build the React console and start the test workshop:

```sh
npm --prefix web ci
npm --prefix web run build
go run ./cmd/hob-preview -data /path/to/private/sample-data
```

Open `http://127.0.0.1:4185`. The test workshop runs the same workspace API, encrypted store, scheduler, report downloads, monitor rules and restricted shares as the console. Its chat uses a scripted example; clock questions read the server clock in the workshop’s configured time zone. Other requests need a configured model. The source buttons change a sample status; preview mode cannot connect to an external host or send notifications. Use a trusted interface for the preview listener.

The header holds the tabs **Chat**, **Board**, **Inbox**, **Schedules**, **Files** and **Team**, the **Jump to job, hob or file** field, and your account menu, which holds Settings and Help. The Inbox tab counts requests that need you and unread deliveries. In Chat, the left column lists your hobs, each with a status ring, its current step and a count of requests waiting on you, then **Job threads**, one per job, and **All jobs**.

1. Open **Chat** with Bracken. Choose **Try an example** and send it. A job card shows Fern’s and Pip’s steps as they run, the step the working hob last reported, how far along it is and when it last changed. The same line shows under Bracken in the channel list and in **Underway**. Expand **Job details** to read each step’s result, then read Bracken’s summary and the attached brief.
2. The **Today** column beside the chat shows what needs you, what is underway, what was delivered in the last 24 hours, today’s calendar and the next schedule runs. **Catch me up** refreshes it. On narrower screens, the **Today** button opens it. Turn off **Show the Today panel** in Settings to hide it.
3. Fern is waiting to open the sample notebook. Choose **Ask why** to send her a question in her own conversation; asking does not answer the request. Then choose **Approve once** or **Deny**. The same request, in the same words, shows in Today, Inbox, Team, Fern’s conversation and the job’s thread. The workshop’s sample request is answered in one click. A real task shows **Review** instead, which opens a drawer with the exact operation, **Approve once**, any grants on offer, **Deny** and **Cancel task**.
4. Open the job from **Job threads** to see its request, steps, any request for you and its deliveries. Write in **Message Fern about this job**: Fern gets the job’s request and latest step with your message. A message there cannot approve, deny or change the job.
5. Open **Board** to see jobs under **Needs you**, **In progress** and **Finished**, filtered by time and by hob. Finished jobs say whether they were done, denied, stopped or failed. Select a card to open its thread in the chat dock. **⌘J** (Ctrl+J) shows or hides the dock, and **Open job** opens the full thread. **New job**, here, on **Team**, in **⌘K** or as `/job` in chat, starts a job now with the hob you pick; **Schedule for later** takes it to the schedule form instead.
6. Press **⌘K** (Ctrl+K), or select the jump field, to go to a page, switch theme, or search jobs, files and schedules. **Ask Bracken** puts what you typed into the main chat’s message box.
7. In **Inbox**, filter by **All**, **Needs you**, **Unread** or **Archived**. Open Pip’s report to ask Pip about it, share it or approve the version. **Files** shows each saved file and note by day, with **All**, **Unread** and **Archived**, search, and filters for type, hob and order. Archiving keeps files, but a note has no file, so a full Inbox (500 entries) clears the oldest archived ones. A report whose entry is cleared stays under **Archived** and cannot be restored. Reopen the report there (under **Archived** if you archived it). Opening it marks it read, and **More actions** holds **Mark unread**, **Archive** and **Restore**. Choose **Ask for changes** under the report, **Compare** the two versions and **Keep it**. A kept version can be shared: choose **Share**, give `reviewer` access and copy the link. **Stop sharing** takes access away. Switch accounts in **Settings** to open the link.
8. Under **Schedules**, choose **New schedule**. Describe the job, pick a hob or **Auto**, then **Once** (a date within a year), **Daily**, **Weekdays**, **Weekly** or **Custom** days, and a time. The time zone is your browser’s until you choose **Change**. The Summary says in plain words when the job runs and lists the next runs. Use **Preview first run** to try it, then **Create schedule**. The workshop also offers **Every 30 seconds · test**. On the Schedules page, open a schedule and choose **Run now** to run it straight away. For a monitor, choose **Watch something**, use **Fill sample connection**, test the read, then optionally enable the fix. Save, choose **Simulate a failure**, then open the watch and use **Check now**.

## Chat beside a page

On **Files**, **Schedules** and a report, a hob’s chat sits to the left of the page when the window is at least 1180px wide. Files and Schedules open the lead’s chat and a report opens its hob’s. The small portraits switch hob, and your choice holds until you open a page that belongs to another hob. Moving between these pages keeps the draft, the scroll position, attachments and any reply on its way.

**Close chat** leaves a **Chat** button in the header, and this browser remembers the choice. **⌘J** (Ctrl+J) shows or hides the panel. **Widen chat** opens the hob’s full chat page; **Put chat back beside the page** returns to where you were. On a report, **Ask** puts that report in the panel’s message box. It stays with that hob’s draft, here and in the full chat, until you remove it. **Settings** and **Today** stay on the full chat page. In a narrower window, **Chat** opens the full page instead. Phones have no panel.

**Team** shows each hob’s status and current work: a request waiting on you, its progress, or its last delivery. An Activity timeline lists recent steps, pauses and deliveries. Hobs show their configured role description on Team; idle hobs are **Available**, including after a delivery.

**Schedules** starts with the week ahead: seven days on your workspace’s clock, with paused schedules marked. Phones show one day at a time. Below it, **On repeat** lists your schedules; the switch pauses or resumes one, and opening it gives **Run now**, **Last job** and **Run history**. **Keeping watch** lists your monitors, with **Check now**, **Remove**, the saved procedure and check history, the last heartbeat, quiet hours and **Pause all watches**. Pausing watches stops automatic source checks; schedules still run.

Your bot routines are listed under **Bot routines**. The week shows only their next run. Expand **Run history** for recent dispatches, skips, execution and pending approvals. **Stored in Inbox** is workspace evidence; **Delivery: unknown** means there is no delivery evidence for that occurrence.

**Settings** saves each change as you make it and says **Saved.** once the server has accepted it. A refused change goes back, with the reason, and leaving the page does not stop a save. Only what you change is sent, so changes made in two places at once are both kept; if they are to the same preference, the later save wins. Under **How hard they work** are the cluster-wide limits on each turn. These wait for **Save**, show who last changed them, and only an operator can change them. **System settings** lists what still needs `config.toml` and a restart.

**Appearance** in Settings switches between **System**, **Light** and **Dark**. System follows the device; the choice is saved in this browser. The lane behind each page follows your clock, with a rough sunrise and sunset for your time zone. Turn off **Follow my time of day** to keep it daytime, or **Let the house move** to keep it still.

On a phone, the header has a **Chat** and **Board** switch and a row of hobs and open jobs. A banner names the first request that needs you; **Review** opens it. The bottom bar holds **Chat**, **Board**, **Inbox**, **Schedules** and **More**, which has Team, Files, All jobs, Settings, Search and Help.

![Bracken’s chat with a running job card at 70%, the same progress in the channel list and Underway, and Fern’s request under Needs you.](../docs/images/hob/catch-up.png)

![The Board with Fern’s request under Needs you and its job thread open in the chat dock.](../docs/images/hob/board.png)

![A new custom schedule on Mondays and Thursdays, with its plain-English summary and next four runs.](../docs/images/hob/new-schedule.png)

Run the workshop browser tests after building the web assets:

```sh
go build -o /absolute/path/to/hob-preview ./cmd/hob-preview
npm --prefix web exec -- playwright install chromium
HOB_PREVIEW_BIN=/absolute/path/to/hob-preview npm --prefix web run test:hearth
```

Set `CHROME_BIN` to use an already installed Chromium or Chrome. CI builds the binary and runs this target with Playwright's Chromium.

The checks are in `web/tests/hearth`, one script per page or feature, each with its own workshop and sample data. They need Linux or macOS. They run three at a time, and one that runs past four minutes is stopped with everything it started, and reported. Name some to run only those, such as `npm --prefix web run test:hearth -- board today`, or run one on its own with `node web/tests/hearth/board.mjs`.

## Enable on a node

In a live Hob chat, a saved reminder shows **Once**, its due time, and **Cancel**. A recurring routine shows its cadence, next run, and **Pause**. The receipts stay beside the chat request when you reload.

![Bracken’s chat with a one-time stretch reminder and a recurring weekday workshop brief.](../docs/images/hob/schedule-receipts.png)

The **Calendar** card in the Today panel shows today’s agenda once you connect [Google Calendar](../docs/user/features/google-calendar.md) and select calendars for the agenda view; until then it offers **How to connect**. Times use the workspace time zone, set under **Time zone** in Settings.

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

Hearth jobs use the normal bot inbox drain and task approvals. Job inputs support small text and CSV. Report exports support PDF, CSV (section/text records), and Markdown. Agents can also call `post_hob_delivery` to send a note or one small exact PDF/CSV/text attachment per turn. They can call `post_hob_progress` to show the step they are on, and optionally a percent, on the job card, channel list and Team; see [Hearth schedules and progress](../docs/user/CHANNELS.md#hearth-schedules-and-progress) for limits and access. Workspace records are encrypted and committed to Raft; its snapshots include workspace jobs, reports, deliveries, settings and monitor rules. Maintain one active Hearth gateway. The browser console must run beside local compute; a remote console frontend cannot serve Hearth yet.

On startup, an existing experimental `<data_dir>/hearth/workspace.enc` and its key are read for migration. An account is imported only when it has no replicated workspace record. A workspace supports up to 32 MiB of uncompressed state and 1 MiB compressed. Schedule and job history have separate limits; old terminal job rows may be reclaimed without removing reports or deliveries.

Standing briefs save a tested source field and optional automatic action, or queue an investigative job on a match. The current connection form supports HTTPS JSON and allowlisted form actions with header or identifier/secret authentication. Arbitrary API discovery and automatic generation or activation of learned skills are not part of this implementation; the existing learned-review screen stays available. A real WHMCS/model-provider integration needs the operator's configured endpoint and credentials. Only the sample workflow is exercised by the preview.

Live automatic actions also require an operator policy allowing `hearth:monitor:write` on the exact fix URL (suffix `#<action>` for form APIs), evaluated against the current execution claims. Enable the monitor separately with its precise trigger and POST body.
