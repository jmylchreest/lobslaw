# Try the Hearth

Build the React console and start the test workshop:

```sh
npm --prefix web ci
npm --prefix web run build
go run ./cmd/hob-preview -data /path/to/private/sample-data
```

Open `http://127.0.0.1:4185`. The test workshop runs the same workspace API, encrypted store, scheduler, report downloads, monitor rules and restricted shares as the console. Its chat uses a scripted example; clock questions read the server clock in the workshop’s configured time zone. Other requests need a configured model. The source buttons change a sample status; preview mode cannot connect to an external host or send notifications. Use a trusted interface for the preview listener.

The sample team is Bracken, the lead, Hazel, who finds and checks sources, and Quill, who writes reports. The preview saves this team’s workspace in `bracken-hazel-quill/` beneath the `-data` directory. An older preview’s `workspace.enc` and `workspace.key` stay untouched in the original directory; the new team starts fresh and keeps its work across restarts.

The header holds the tabs **Home**, **Jobs**, **Schedules**, **Files** and **Hobs**, the **Jump to job, hob or file** field, and your account menu, which holds Settings and Help. The Home tab counts requests that need you and the Files tab counts unread work. On a hob’s own chat page, the left column lists your hobs, each with a status ring, its current step and a count of requests waiting on you, then **Job threads**, one per job, and **All jobs**.

1. On **Home**, Bracken’s chat sits beside the page. Choose **Try an example** and send it. A job card shows Hazel’s and Quill’s steps as they run, the step the working hob last reported, how far along it is and when it last changed. The same work shows under **Running** on Home. Expand **Job details** to read each step’s result, then read Bracken’s summary and the attached brief.
2. **Home** says what needs you in a headline and shows a card for each request, what is new for you, what is running, and **Later today**: your calendar and the next scheduled runs. When more requests wait than fit, a link leads to the rest. **Catch me up** checks everything again. A new workshop with no hobs offers three to add.
3. Hazel is waiting to open the sample notebook. Choose **Ask why** to send her a question in her own conversation; asking does not answer the request. Then choose **Approve once** or **Deny**. The same request, in the same words, shows on Home, Hobs, Hazel’s conversation and the job’s page. The workshop’s sample request is answered in one click. A real task shows **Review** instead, which opens the request’s own page. It shows the exact operation and its details, with **Allow once**, any wider grant on offer, extra budget, **No** and **stop the whole job**, and it offers the next waiting request once you have decided. **All requests** lists every task, with filters.
4. Open the job from **Jobs**, or from **Job threads** beside a hob’s chat. Its page shows what was asked and where it came from (a new assignment, chat, a schedule, a watch or an earlier job), what has been done so far, every delivery and its version, any request for you and your messages about it. Steps are listed only for work the lead hob shared out in chat; other jobs show the last step and percent the hob reported. Write in **Message Hazel about this job**: Hazel gets the job’s request and latest step with your message. A message there cannot approve, deny or change the job. **Stop this job** asks you to confirm, **Start again** queues a new job after one fails or stops, and a finished job can be saved as a routine or skill under **Teach it once**. The job record links to the task evidence for a real task. `/jobs/…` and `/threads/…` addresses open this same page.
5. Open **Jobs** to see them under **Waiting for you**, **Running**, **Finished** and **Coming up**, filtered by time and by hob. The time filter covers finished jobs, so nothing still open is hidden. Finished jobs say whether they were done, denied, stopped or failed. Choose a job to open its page. **Coming up** lists the next scheduled runs. **New job**, here, in **⌘K** or as `/job` in chat, and **Give a job** on a hob’s page open the form; **When?** starts it now or on a schedule.
6. Press **⌘K** (Ctrl+K), or select the jump field, to go to a page, switch theme, or search jobs, files and schedules. **Ask Bracken** puts what you typed into the message box of Bracken’s chat.
7. **Files** shows each saved file and note by day, with **All**, **Unread** and **Archived**, search, and filters for type, hob and order. Archiving keeps files, but a note has no file, so once 500 deliveries are stored the oldest archived ones are cleared. A report whose entry is cleared stays under **Archived** and cannot be restored. Open Quill’s report to ask Quill about it or share it. Opening it marks it read, and **More actions** holds **Mark unread**, **Archive** and **Restore**. Choose **Ask for changes** under the report. The page stays on the version you opened until you choose **Show version 2**; then **Compare** the two and **Keep it**. A kept version can be shared: choose **Share**, give `reviewer` access and copy the link. **Stop sharing** takes access away. Switch accounts in **Settings** to open the link.
8. Under **Schedules**, choose **New schedule**, which opens **New job** set to **Daily**. Say what needs doing, pick a hob or **Anyone**, then **Now**, **Once** (a date within a year), **Daily**, **Weekdays**, **Weekly** or **Custom** days, and a time. The time zone is the one saved in Settings, or your browser’s, and you can pick another. The Summary says in plain words when the job runs and lists the next runs. **Try it once** starts the job now and keeps the form; **Start the schedule** saves it. **Name, files and links** holds the title and anything the hob should read. What you write is kept while you look elsewhere. The workshop also offers **Every 30 seconds · test**; on the Schedules page, open a schedule and choose **Run now** to run it straight away.
9. Choose **Watch something**, or **Watch for a change** on New job. Fill in the sentence, use **Fill sample connection** in the workshop, and **Try it now**. **Needs a password or a fix?** holds the credential, the exact fix and the follow-up job. Choose **Start watching**, then on Schedules choose **Simulate a failure**, open the watch and use **Check now**.

## Chat beside a page

On every page except a shared report, the full chat and one job, which has its own conversation, a hob’s chat sits to the left of the page when the window is at least 1180px wide. A report, a note, a request or a hob’s own page opens that hob’s chat; the others open the lead’s. The small portraits switch hob, and your choice holds until you open a page that belongs to another hob. Moving between these pages keeps the draft, the scroll position, attachments and any reply on its way.

**Close chat** leaves a **Chat** button in the header, and this browser remembers the choice. **⌘J** (Ctrl+J) shows or hides the panel. **Widen chat** opens the hob’s full chat page; **Put chat back beside the page** returns to where you were. On a report, **Ask** puts that report in the panel’s message box. It stays with that hob’s draft, here and in the full chat, until you remove it. Chat **Settings** stay on the full chat page. In a narrower window, **Chat** opens the full page instead. Phones have no panel.

**Hobs** has a card for each hob: what they are doing now, anything waiting on you, and what they last delivered, with the team’s recent activity below. A hob with nothing to do is **Ready for a job**. Open a hob to see everything they may use (the sample workshop has no tool list), the **Standing notes** they should always know, and their past work. **Rest for now** stops them taking new work until **Wake up**. **Change** opens the tools editor, and changes apply from their next turn. You can delete a hob from the same page.

**Schedules** starts with the week ahead: seven days on your workspace’s clock, with paused schedules marked. Phones show one day at a time. Below it, **On repeat** lists your schedules; the switch pauses or resumes one, and opening it gives **Run now**, **Last job** and **Run history**. **Keeping watch** lists your monitors, with **Check now**, **Remove**, the saved procedure and check history, the last heartbeat, quiet hours and **Pause all watches**. Pausing watches stops automatic source checks; schedules still run.

Your bot routines are listed under **Bot routines**. The week shows only their next run. Expand **Run history** for recent dispatches, skips, execution and pending approvals. **Stored in Inbox** is workspace evidence; **Delivery: unknown** means there is no delivery evidence for that occurrence.

**Settings** saves each change as you make it and says **Saved.** once the server has accepted it. A refused change goes back, with the reason, and leaving the page does not stop a save. Only what you change is sent, so changes made in two places at once are both kept; if they are to the same preference, the later save wins. Under **How hard they work** are the cluster-wide limits on each turn. These wait for **Save**, show who last changed them, and only an operator can change them. **System settings** lists what still needs `config.toml` and a restart.

**Appearance** in Settings switches between **System**, **Light** and **Dark**. System follows the device; the choice is saved in this browser. The lane behind each page follows your clock, with a rough sunrise and sunset for your time zone. Turn off **Follow my time of day** to keep it daytime, or **Let the house move** to keep it still.

On a phone, **Home** shows one request at a time, with **Later** moving to the next, and a message box that opens the lead’s chat with what you typed. **Jobs** can show one group at a time. Lists, forms, settings and chats have a row of hobs and open jobs at the top, starting with whatever needs you. Slide it along to see the rest. Home, and the page of a single hob, job, report or request, leave it out. On a hob’s chat a banner names the first request that needs you; **Review** opens it. The bottom bar holds **Home**, **Jobs**, **Schedules**, **Files** and **More**, which has Hobs, Settings, Search, Help and your workshops.

![A new custom schedule on Mondays and Thursdays, with its plain-English summary and next four runs.](../docs/images/hob/new-schedule.png)

Run the workshop browser tests after building the web assets:

```sh
go build -o /absolute/path/to/hob-preview ./cmd/hob-preview
npm --prefix web exec -- playwright install chromium
HOB_PREVIEW_BIN=/absolute/path/to/hob-preview npm --prefix web run test:hearth
```

Set `CHROME_BIN` to use an already installed Chromium or Chrome. CI builds the binary and runs this target with Playwright's Chromium.

The checks are in `web/tests/hearth`, one script per page or feature, each with its own workshop and sample data. They need Linux or macOS. They run three at a time, and one that runs past four minutes is stopped with everything it started, and reported. Name some to run only those, such as `npm --prefix web run test:hearth -- jobs home`, or run one on its own with `node web/tests/hearth/jobs.mjs`. `SHARE=1/2` runs one half and `SHARE=2/2` the other, which is how CI splits them between two runners.

## Enable on a node

In a live Hob chat, a saved reminder shows **Once**, its due time, and **Cancel**. A recurring routine shows its cadence, next run, and **Pause**. The receipts stay beside the chat request when you reload.

![Bracken’s chat with a one-time stretch reminder and a recurring weekday workshop brief.](../docs/images/hob/schedule-receipts.png)

**Later today** on Home shows today’s agenda once you connect [Google Calendar](../docs/user/features/google-calendar.md) and select calendars for the agenda view; until then it offers **How to connect**. Times use the workspace time zone, set under **Time zone** in Settings.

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

Hearth jobs use the normal bot inbox drain and task approvals. Job inputs support small text and CSV. Report exports support PDF, CSV (section/text records), and Markdown. Agents can also call `post_hob_delivery` to send a note or one small exact PDF/CSV/text attachment per turn. They can call `post_hob_progress` to show the step they are on, and optionally a percent, on the job card, job page, channel list and Hobs; see [Hearth schedules and progress](../docs/user/CHANNELS.md#hearth-schedules-and-progress) for limits and access. Workspace records are encrypted and committed to Raft; its snapshots include workspace jobs, reports, deliveries, settings and monitor rules. Maintain one active Hearth gateway. The browser console must run beside local compute; a remote console frontend cannot serve Hearth yet.

On startup, an existing experimental `<data_dir>/hearth/workspace.enc` and its key are read for migration. An account is imported only when it has no replicated workspace record. A workspace supports up to 32 MiB of uncompressed state and 1 MiB compressed. Schedule and job history have separate limits; old terminal job rows may be reclaimed without removing reports or deliveries.

Standing briefs save a tested source field and optional automatic action, or queue an investigative job on a match. The current connection form supports HTTPS JSON and allowlisted form actions with header or identifier/secret authentication. Arbitrary API discovery and automatic generation or activation of learned skills are not part of this implementation; the existing learned-review screen stays available. A real WHMCS/model-provider integration needs the operator's configured endpoint and credentials. Only the sample workflow is exercised by the preview.

Live automatic actions also require an operator policy allowing `hearth:monitor:write` on the exact fix URL (suffix `#<action>` for form APIs), evaluated against the current execution claims. Enable the monitor separately with its precise trigger and POST body.
