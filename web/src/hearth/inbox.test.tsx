import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { pages } from "../pages";
import { Hearth } from "./Hearth";
import type { Snapshot } from "./model";

const harness = vi.hoisted(() => ({ index: 0, values: [] as unknown[] }));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useState: (initial: unknown) => {
    const index = harness.index++;
    return [index in harness.values ? harness.values[index] : typeof initial === "function" ? initial() : initial, vi.fn()];
  },
}));
vi.mock("../components/ChatSessions", () => ({ useChatSessions: () => ({ sessions: {} }), useChatAsks: () => ({}), useChatReports: () => ({ reports: {}, attach: () => {} }) }));
vi.mock("../routes/BotRoom", () => ({ BotRoom: () => null }));

beforeEach(() => vi.stubGlobal("localStorage", { getItem: () => null }));
afterEach(() => vi.unstubAllGlobals());

function render(route: string, state: string, extra: Partial<Snapshot> = {}, task = "task-1", approvals: unknown[] = []) {
  const snapshot = { artifacts: [], deliveries: [], schedules: [], monitors: [], last: "", prefs: { timezone: "UTC" }, demo: !!extra.demo, chatStarted: extra.chatStarted,
    jobs: [{ id: "scan", bot: "fern", team: "ours", state, task, title: "Pricing scan", number: 142, created: "2026-12-06T12:00:00Z" }] } as unknown as Snapshot;
  snapshot.jobs = [...snapshot.jobs!, ...extra.jobs ?? []];
  snapshot.deliveries = extra.deliveries ?? [];
  snapshot.artifacts = extra.artifacts ?? [];
  snapshot.schedules = extra.schedules ?? [];
  snapshot.progress = extra.progress;
  snapshot.now = extra.now ?? "";
  harness.index = 0;
  harness.values = [false, approvals, [], snapshot, [{ id: "fern", display_name: "Fern", enabled: true, group_id: "ours" }],
    [{ id: "ours", name: "Hollow Lane workshop", is_default: true }], "user:james", "James", "", "", ""];
  return renderToStaticMarkup(<MemoryRouter initialEntries={[route]}><Hearth pages={pages}/></MemoryRouter>);
}

const inbox = (state: string, extra?: Partial<Snapshot>, task?: string) => render("/inbox?filter=needs", state, extra, task).match(/<article class="hb-needs-card"[^>]*>(.*?)<\/article>/s)![1];
const roster = (state: string, extra?: Partial<Snapshot>, task?: string) => render("/hobs", state, extra, task).match(/<article class="hb-team-card[^"]*"[^>]*>(.*?)<\/article>/s)![0];

const review = /<button type="button" class="hb-btn primary" aria-haspopup="dialog" aria-describedby="[^"]+">Review<\/button>/;

it("offers a real task's request for review in the drawer, never in one click", () => {
  const card = inbox("waiting");
  expect(card).toContain("<h3 id=\"needs-scan\">Fern needs your approval</h3>");
  expect(card).toContain("<p>Pricing scan is paused until you decide.</p>");
  expect(card).toMatch(review);
  expect(card).not.toContain("Approve once");
  expect(card).not.toContain(">Deny<");
  // Every needs-you card carries the same label, whatever kind of request it holds.
  expect(card).toContain("<span>Fern needs you</span>");
});

it("answers the sample workshop's request in one click, worded as everywhere else", () => {
  const card = inbox("waiting", { demo: true }, "sample");
  expect(card).toContain("Fern wants to open Sample notebook");
  expect(card).toContain("Read-only, for Pricing scan only. The job is paused.");
  // Until the visitor has sent a message, trying the example outranks a request they never started.
  expect(card).toMatch(/<button type="button" class="hb-btn" aria-describedby="needs-scan">Approve once<\/button><button type="button" class="hb-btn" aria-describedby="needs-scan">Deny<\/button>/);
  expect(inbox("waiting", { demo: true, chatStarted: true }, "sample")).toMatch(/<button type="button" class="hb-btn primary" aria-describedby="needs-scan">Approve once<\/button>/);
  expect(card).not.toContain("aria-haspopup");
  expect(card).toContain("<span>Fern needs you</span>");
  // The same request, the same words and the same actions, on the Team roster.
  const row = roster("waiting", { demo: true }, "sample");
  expect(row).toContain("Fern wants to open Sample notebook");
  expect(row).toContain(">Approve once</button>");
});

it("shows a task approval with no job behind it on the hob's Team card, for review", () => {
  const approval = { id: "task-9", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: "2026-12-06T12:00:00Z",
    operation: { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page" } };
  const row = render("/hobs", "done", {}, "", [approval]).match(/<article class="hb-team-card[^"]*"[^>]*>(.*?)<\/article>/s)![0];
  expect(row).toContain('<article class="hb-team-card asks"');
  expect(row).toContain('<p class="hb-team-title">Open the pricing page</p><p class="hb-team-meta">Paused ');
  expect(row).toContain('<p class="hb-team-question" id="request-fern">Fern needs your approval</p>');
  // The same card in the Inbox, under the same label.
  expect(render("/inbox?filter=needs", "done", {}, "", [approval])).toContain("<span>Fern needs you</span>");
  expect(row).toMatch(/<button type="button" class="hb-btn primary" aria-haspopup="dialog" aria-describedby="request-fern">Review<\/button>/);
  expect(row).not.toContain("Approve once");
});

it("sends an uncertain job to review what happened, not to an answer", () => {
  const card = inbox("uncertain");
  expect(card).toContain("Fern’s last step may have run");
  expect(card).toContain("Check what happened to Pricing scan before running it again.");
  expect(card).toMatch(review);
  expect(card).not.toContain("Answer");
  expect(card).not.toContain("Approve once");
  // Without a task record, the job page is where recovery happens.
  expect(inbox("uncertain", {}, "")).toMatch(/href="\/jobs\/scan"[^>]*>Review<\/a>/);
});

it("offers review, not an answer or a new job, for a hob whose job is uncertain", () => {
  const row = roster("uncertain");
  expect(row).toContain("Fern’s last step may have run");
  expect(row).toContain("Check what happened to Pricing scan before running it again.");
  expect(row).toMatch(/href="\/jobs\/scan"[^>]*>Review what happened/);
  expect(row).not.toContain("a job");
  expect(row).not.toContain("Answer");
  const waiting = roster("waiting");
  expect(waiting).toContain("Fern needs your approval");
  expect(waiting).toMatch(review);
  expect(waiting).not.toContain("Approve once");
});

it("sums up as many hobs needing you as there are needs-you cards, an uncertain outcome included", () => {
  const page = render("/hobs", "uncertain");
  expect(page.match(/<article class="hb-team-card asks"/g)).toHaveLength(1);
  expect(page).toContain("<h1>Your team</h1><p>One hob needs you.</p>");
});

it("opens the thread of work the lead handed a hob in chat from its working card", () => {
  const snapshot = { artifacts: [], deliveries: [], schedules: [], monitors: [], jobs: [], last: "", now: "", prefs: { timezone: "UTC" }, demo: true } as unknown as Snapshot;
  const work = [{ id: "step-1", recipient: "pip", sender: "bot:bracken", kind: "task", status: "claimed", subject: "Summarise the notes", origin_turn_id: "turn-1", created_at: "2026-12-06T12:00:00Z" }];
  const bots = [{ id: "bracken", display_name: "Bracken", enabled: true, is_coordinator: true, group_id: "ours" }, { id: "pip", display_name: "Pip", enabled: true, group_id: "ours" }];
  harness.index = 0;
  harness.values = [false, [], work, snapshot, bots, [{ id: "ours", name: "Hollow Lane workshop", is_default: true }], "user:james", "James", "", "", ""];
  const page = renderToStaticMarkup(<MemoryRouter initialEntries={["/hobs"]}><Hearth pages={pages}/></MemoryRouter>);
  const pip = page.match(/<article class="hb-team-card working" aria-labelledby="team-pip">(.*?)<\/article>/s)![0];
  expect(pip).toMatch(/href="\/threads\/turn-1"[^>]*>Open job thread</);
  expect(pip).not.toContain("Watch");
});

it("keeps links to current work and results beside an uncertain job's review", () => {
  const working = roster("uncertain", { jobs: [{ id: "draft", bot: "fern", team: "ours", state: "working", title: "Draft report", created: "2026-12-06T12:30:00Z" }] } as unknown as Partial<Snapshot>);
  expect(working).toMatch(/href="\/jobs\/draft"[^>]*>Draft report/);
  expect(working).toMatch(/href="\/threads\/draft"[^>]*>Open job thread</);
  expect(working).toMatch(/href="\/jobs\/scan"[^>]*>Review what happened/);
  const result = roster("uncertain", { deliveries: [{ id: "brief", bot: "fern", team: "ours", kind: "result", title: "Workshop brief", date: "2026-12-06T12:30:00Z" }] } as unknown as Partial<Snapshot>);
  expect(result).toMatch(/href="\/inbox\/brief"[^>]*>Workshop brief/);
  expect(result).toMatch(/href="\/jobs\/scan"[^>]*>Review what happened/);
});

const report = (approved?: number, read = true) => ({
  artifacts: [{ id: "support-report", title: "What people keep asking us", bot: "fern", team: "ours", approved, versions: [{ number: 1, date: "2026-12-06T12:30:00Z", job: "", files: [{ format: "pdf", name: "support-report.pdf", size: 2048 }],
    text: "I read the queue.\n\n## Is it *still* working?\n\nShow the step.\n\n## Where did that number come from?\n\nCite it." }] }],
  deliveries: [{ id: "support-report", bot: "fern", team: "ours", kind: "result", title: "What people keep asking us", date: "2026-12-06T12:30:00Z", artifact: "support-report", version: 1, read, archived: false, text: "" }],
}) as unknown as Partial<Snapshot>;

it("reads a report as a document with numbered findings, file chips and its version actions", () => {
  const page = render("/inbox/support-report", "done", report());
  expect(page).toContain('<p class="hb-paper-eyebrow">Report</p><h2>What people keep asking us</h2>');
  expect(page).toContain('<div class="hb-report-lead"><div class="md"><p>I read the queue.</p>');
  // Headings become numbered findings, and their titles are plain text without the Markdown markers.
  expect(page).toMatch(/<ol class="hb-finding-list"><li class="hb-finding"><span class="hb-finding-number" aria-hidden="true">1<\/span><div><h3>Is it still working\?<\/h3>/);
  expect(page).toContain('<span class="hb-finding-number" aria-hidden="true">2</span><div><h3>Where did that number come from?</h3>');
  expect(page).toContain('<a class="hb-file-chip" href="/v1/hearth/artifacts/support-report/1/pdf" download="support-report.pdf"><span class="hb-file-type pdf">PDF</span><span class="hb-file-name">support-report.pdf</span><span class="hb-file-size">2 KB</span><span class="sr-only">, download</span></a>');
  expect(page).toMatch(/<a class="hb-btn" href="[^"]+"[^>]*>Ask (<!-- -->)?Fern<\/a>/);
  expect(page).toMatch(/<a class="hb-btn" href="\/artifacts\/support-report\?version=1&amp;section=share"[^>]*>Share<\/a>/);
  expect(page).toContain(">Approve version</button>");
  // Mark read and Archive are icon buttons named for their action.
  expect(page).toMatch(/<button type="button" class="hb-icon-btn hb-reader-icon" aria-label="Mark unread" title="Mark unread">/);
  expect(page).toMatch(/<button type="button" class="hb-icon-btn hb-reader-icon" aria-label="Archive" title="Archive">/);
  // The version chip can take focus, so approving can move focus onto it when the button goes.
  expect(page).toContain('<span class="hb-version-chip" tabindex="-1">v1</span>');
  // An approved version says so, and has nothing left to approve.
  const approved = render("/inbox/support-report", "done", report(1));
  expect(approved).toContain('<span class="hb-version-chip" tabindex="-1">v1 · Approved</span>');
  expect(approved).not.toContain("Approve version");
});

it("summarises a row in plain text, removing Markdown syntax and nothing else", () => {
  const update = { id: "note", bot: "fern", team: "ours", kind: "update", title: "Queue note", date: "2026-12-06T12:30:00Z", read: true, archived: false,
    text: "> Issue #42 is **closed**; see [the log](https://example.com) and `file_name` > limit." };
  const row = render("/inbox", "done", { deliveries: [update] } as unknown as Partial<Snapshot>).match(/<span class="hb-row-summary">(.*?)<\/span>/s)![1];
  expect(row).toBe("Fern · Issue #42 is closed; see the log and file_name &gt; limit.");
});

it("marks a report's row with its file type and an unread dot", () => {
  const row = (read: boolean) => render("/inbox", "done", report(undefined, read)).match(/<button type="button" class="(hb-inbox-row[^"]*)"[^>]*>(.*?)<\/button>/s)!;
  const [, unreadClass, unread] = row(false);
  expect(unreadClass).toBe("hb-inbox-row on unread");
  expect(unread).toMatch(/^<span class="hb-dot" role="img" aria-label="Unread"><\/span><span class="hb-row-tile" aria-hidden="true">PDF<\/span>/);
  expect(unread).toContain("<strong>What people keep asking us</strong>");
  // A read row keeps the dot's space, so titles stay aligned.
  const [, readClass, read] = row(true);
  expect(readClass).toBe("hb-inbox-row on");
  expect(read).toMatch(/^<span class="hb-dot-space" aria-hidden="true"><\/span>/);
  expect(read).not.toContain("Unread");
});

it("shows what each hob is doing now, then the team's activity", () => {
  const working = render("/hobs", "working");
  expect(working).toContain("<h1>Your team</h1><p>Fern is working.</p>");
  const busy = working.match(/<article class="hb-team-card working"[^>]*>(.*?)<\/article>/s)![0];
  // Without a progress report there is no bar: the card names the work and when it started.
  expect(busy).not.toContain('role="progressbar"');
  expect(busy).toContain('<p class="hb-team-title"><span class="hb-team-number">HOB-142</span>Pricing scan</p><div class="hb-work-progress"><p class="hb-work-progress-meta">In progress · started ');
  expect(busy).toContain('<span class="hb-team-chip working">Working</span>');
  expect(busy).toMatch(/href="\/threads\/scan"[^>]*>Open job thread</);
  const free = render("/hobs", "delivered", { ...report(), schedules: [{ id: "daily", bot: "fern", title: "Daily pricing check", next: "2099-01-05T06:30:00Z", paused: false }] } as unknown as Partial<Snapshot>);
  const card = free.match(/<article class="hb-team-card available"[^>]*>(.*?)<\/article>/s)![0];
  expect(card).toContain('<span class="hb-team-label">Last delivered</span>');
  expect(card).toMatch(/href="\/inbox\/support-report"[^>]*>What people keep asking us/);
  expect(card).toMatch(/<time class="hb-team-time" dateTime="2099-01-05T06:30:00Z">\d{1,2}:\d\d( [AP]M)?<\/time><span class="grow">Daily pricing check<\/span><span class="hb-team-day">[^<]+<\/span>/);
  expect(card).toMatch(/>Give (<!-- -->)?Fern(<!-- -->)? a job<\/button>/);
  expect(free).toContain('<h2 id="team-activity">Activity</h2>');
  expect(free).toMatch(/<aside class="hb-team-activity" aria-labelledby="team-activity">/);
  expect(free).toMatch(/<strong>Fern<\/strong> (<!-- -->)?delivered(<!-- -->)? <a href="\/inbox\/support-report"[^>]*>What people keep asking us<\/a><\/p><span class="hb-team-tag delivered">Delivered<\/span>/);
});

it("links a moved hob's roster row to its result in this workshop", () => {
  const delivery = (id: string, team: string, date: string) => ({ id, bot: "fern", team, kind: "result", title: id, date });
  const row = roster("uncertain", { deliveries: [delivery("old-workshop", "theirs", "2026-12-06T13:00:00Z"), delivery("this-workshop", "ours", "2026-12-06T12:30:00Z")] } as unknown as Partial<Snapshot>);
  expect(row).toMatch(/href="\/inbox\/this-workshop"[^>]*>this-workshop/);
  expect(row).not.toContain("old-workshop");
  // Nor does the team's activity list another workshop's delivery.
  expect(render("/hobs", "uncertain", { deliveries: [delivery("old-workshop", "theirs", "2026-12-06T13:00:00Z")] } as unknown as Partial<Snapshot>)).not.toContain("old-workshop");
});

const reported = (seconds: number, percent?: number) => ({
  now: "2026-12-09T12:00:00Z",
  progress: [{ task: "task-1", job: "scan", bot: "fern", team: "ours", step: "Comparing \u202Ethree pricing pages", percent, updated: new Date(Date.parse("2026-12-09T12:00:00Z") - seconds * 1000).toISOString() }],
}) as Partial<Snapshot>;
const workingCard = (extra: Partial<Snapshot>) => render("/hobs", "working", extra).match(/<article class="hb-team-card working"[^>]*>(.*?)<\/article>/s)![0];

it("shows a working hob's reported percent, bar and step on its Team card", () => {
  const card = workingCard(reported(12, 60));
  expect(card).toContain('<p class="hb-team-title"><span class="hb-team-number">HOB-142</span>Pricing scan<span class="hb-team-percent">60%</span></p>');
  expect(card).toMatch(/<span class="hb-progress-bar" role="progressbar" aria-label="Fern&#x27;s progress" aria-valuemin="0" aria-valuemax="100" aria-valuenow="60"><i style="width:60%"><\/i><\/span>/);
  // The hob's words are plain text and isolated; the card already names the hob.
  expect(card).toMatch(/<span class="hb-progress-note"><bdi>Comparing \u202Ethree pricing pages<\/bdi> <span class="hb-progress-age">· updated 12s ago<\/span><\/span>/);
});

it("shows the step without a bar when the hob gives no percent", () => {
  const card = workingCard(reported(40));
  expect(card).not.toContain('role="progressbar"');
  expect(card).not.toContain("hb-team-percent");
  expect(card).toContain("<bdi>Comparing \u202Ethree pricing pages</bdi>");
});

it("drops a stale report's percent and says how long the hob has been quiet", () => {
  const card = workingCard(reported(6 * 60, 60));
  expect(card).not.toContain('role="progressbar"');
  expect(card).not.toContain("hb-team-percent");
  expect(card).toMatch(/<span class="hb-progress-note stale">.*no update for 6m<\/span>/s);
});

it("puts a working hob's fresh report under its name in the hob list", () => {
  const list = (extra: Partial<Snapshot>) => render("/threads", "working", extra).match(/<nav class="hb-channel-list"[^>]*>(.*?)<\/nav>/s)![1];
  const fresh = list(reported(12, 60));
  expect(fresh).toMatch(/aria-label="Fern, working, lead" aria-describedby="[^"]+-fern-progress"/);
  expect(fresh).toMatch(/<span class="hb-channel-status" id="[^"]+-fern-progress"><span class="sr-only">Working · <\/span><bdi>Comparing \u202Ethree pricing pages<\/bdi> <span class="hb-channel-percent">60%<\/span><\/span>/);
  for (const quiet of [list(reported(6 * 60, 60)), list({})]) {
    expect(quiet).not.toContain("hb-channel-status");
    expect(quiet).not.toContain("aria-describedby");
  }
});

it("lists job threads under the hobs in the channel list, which Inbox, Team and Schedules leave out", () => {
  const list = render("/threads", "waiting").replaceAll(" data-discover=\"true\"", "").match(/<nav class="hb-channel-list"[^>]*>(.*?)<\/nav>/s)![1];
  expect(list).toMatch(/<div class="hb-thread-group" role="group" aria-labelledby="([^"]+)"><div class="hb-eyebrow" id="\1">Job threads<\/div>/);
  expect(list).toContain('<a class="hb-thread-row attention" href="/threads/scan"><span class="hb-thread-number">HOB-142</span><span class="hb-thread-title"><bdi dir="auto">Pricing scan</bdi></span><span class="sr-only">, needs you, 1 request</span>');
  for (const route of ["/inbox", "/hobs", "/schedules"]) expect(render(route, "waiting")).not.toContain("hb-thread-row");
});
