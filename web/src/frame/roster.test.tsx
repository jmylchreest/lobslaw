import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { pages } from "../pages";
import { Hearth } from "./Hearth";
import type { Snapshot } from "../lib/model";

const harness = vi.hoisted(() => ({ index: 0, values: [] as unknown[] }));
vi.mock("../frame/useSettled", () => ({ useSettled: () => true }));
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
    [{ id: "ours", name: "Hollow Lane workshop", is_default: true }], "user:james", "James", "", "", "", { workspace: true, hobs: true, approvals: true, activity: true }];
  return renderToStaticMarkup(<MemoryRouter initialEntries={[route]}><Hearth pages={pages}/></MemoryRouter>);
}

const home = (state: string, extra?: Partial<Snapshot>, task?: string) => render("/", state, extra, task).match(/<article class="hb-request-card"[^>]*>(.*?)<\/article>/s)![1];
const card = (html: string, hob = "fern") => html.match(new RegExp(`<article class="hb-hob-card"[^>]*aria-labelledby="hob-${hob}">(.*?)</article>`, "s"))![0];
const roster = (state: string, extra?: Partial<Snapshot>, task?: string) => card(render("/hobs", state, extra, task));

const review = /<a class="hb-btn primary" aria-describedby="[^"]+" href="\/approvals\/[^"]+"[^>]*>Review<\/a>/;

it("offers a real task's request for review on its page, never in one click", () => {
  const asked = home("waiting");
  expect(asked).toMatch(/<h2 id="[^"]+">Fern needs your approval<\/h2>/);
  expect(asked).toContain("<p>Pricing scan is paused until you decide.</p>");
  expect(asked).toMatch(review);
  expect(asked).not.toContain("Approve once");
  expect(asked).not.toContain(">Deny<");
});

it("answers the sample workshop's request in one click, worded as everywhere else", () => {
  const asked = home("waiting", { demo: true }, "sample");
  expect(asked).toContain("Fern wants to open Sample notebook");
  expect(asked).toContain("Read-only, for Pricing scan only. The job is paused.");
  // Until the visitor has sent a message, trying the example outranks a request they never started.
  expect(asked).toMatch(/<button type="button" class="hb-btn" aria-disabled="true" aria-describedby="[^"]+">Approve once<\/button><button type="button" class="hb-btn" aria-disabled="true" aria-describedby="[^"]+">Deny<\/button>/);
  expect(home("waiting", { demo: true, chatStarted: true }, "sample")).toMatch(/<button type="button" class="hb-btn primary" aria-disabled="true" aria-describedby="[^"]+">Approve once<\/button>/);
  expect(asked).not.toContain(">Review<");
  // Hob cards show the same request, words and actions.
  const row = roster("waiting", { demo: true }, "sample");
  expect(row).toContain("Fern wants to open Sample notebook");
  expect(row).toContain(">Approve once</button>");
});

it("shows a task approval with no job behind it on the hob's card, for review", () => {
  const approval = { id: "task-9", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: "2026-12-06T12:00:00Z",
    operation: { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page" } };
  const row = card(render("/hobs", "done", {}, "", [approval]));
  expect(row).toContain('data-status="Needs you"');
  expect(row).toContain("Open the pricing page, paused ");
  const [, question] = row.match(/<p class="hb-now-line" id="([^"]+)">Fern needs your approval<\/p>/)!;
  // The same request, under the same words, on Home.
  expect(render("/", "done", {}, "", [approval])).toContain(">Fern needs your approval</h2>");
  expect(row).toMatch(new RegExp(`<a class="hb-btn primary" aria-describedby="${question}" href="/approvals/task-9"[^>]*>Review</a>`));
  expect(row).not.toContain("Approve once");
});

it("sends an uncertain job to review what happened, not to an answer", () => {
  const asked = home("uncertain");
  expect(asked).toContain("Fern’s last step may have run");
  expect(asked).toContain("Check what happened to Pricing scan before running it again.");
  expect(asked).toMatch(review);
  expect(asked).not.toContain("Answer");
  expect(asked).not.toContain("Approve once");
  // Without a task record, the job page is where recovery happens.
  expect(home("uncertain", {}, "")).toMatch(/href="\/jobs\/scan"[^>]*>Review<\/a>/);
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
  expect(page.match(/<article class="hb-hob-card" data-status="Needs you"/g)).toHaveLength(1);
  expect(page).toContain('<p class="hb-page-intro">One hob needs you.</p>');
});

it("opens the thread of work the lead handed a hob in chat from its working card", () => {
  const snapshot = { artifacts: [], deliveries: [], schedules: [], monitors: [], jobs: [], last: "", now: "", prefs: { timezone: "UTC" }, demo: true } as unknown as Snapshot;
  const work = [{ id: "step-1", recipient: "pip", sender: "bot:bracken", kind: "task", status: "claimed", subject: "Summarise the notes", origin_turn_id: "turn-1", created_at: "2026-12-06T12:00:00Z" }];
  const bots = [{ id: "bracken", display_name: "Bracken", enabled: true, is_coordinator: true, group_id: "ours" }, { id: "pip", display_name: "Pip", enabled: true, group_id: "ours" }];
  harness.index = 0;
  harness.values = [false, [], work, snapshot, bots, [{ id: "ours", name: "Hollow Lane workshop", is_default: true }], "user:james", "James", "", "", ""];
  const page = renderToStaticMarkup(<MemoryRouter initialEntries={["/hobs"]}><Hearth pages={pages}/></MemoryRouter>);
  const pip = card(page, "pip");
  expect(pip).toContain('data-status="Working"');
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

it("shows what each hob is doing now, then the team's activity", () => {
  const working = render("/hobs", "working");
  expect(working).toContain('<h1 class="hb-page-title" tabindex="-1">One hob lives here</h1><p class="hb-page-intro">Fern is working.</p>');
  const busy = card(working);
  // Without a progress report there is no bar: the card names the work and when it started.
  expect(busy).not.toContain('role="progressbar"');
  expect(busy).toContain('<p class="hb-now-line"><span class="hb-now-number">HOB-142 </span>Pricing scan</p><div class="hb-work-progress"><p class="hb-work-progress-meta">In progress · started ');
  expect(busy).toContain('data-status="Working"');
  expect(busy).toMatch(/href="\/threads\/scan"[^>]*>Open job thread</);
  const free = render("/hobs", "delivered", { ...report(), schedules: [{ id: "daily", bot: "fern", title: "Daily pricing check", next: "2099-01-05T06:30:00Z", paused: false }] } as unknown as Partial<Snapshot>);
  const resting = card(free);
  expect(resting).toContain(">Ready for a job</p>");
  expect(resting).toContain(">Last delivered </span>");
  expect(resting).toMatch(/href="\/inbox\/support-report"[^>]*>What people keep asking us/);
  expect(resting).toMatch(/<time dateTime="2099-01-05T06:30:00Z">\d{1,2}:\d\d( [AP]M)?(<!-- -->)?, /);
  expect(resting).toContain("Daily pricing check");
  expect(free).toMatch(/<h2 id="[^"]+">(Today|Activity)<\/h2>/);
  expect(free).toMatch(/<strong>Fern<\/strong> (<!-- -->)?delivered(<!-- -->)? <a href="\/inbox\/support-report"[^>]*>What people keep asking us<\/a><\/p><span class="hb-activity-tag">Delivered<\/span>/);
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
const workingCard = (extra: Partial<Snapshot>) => card(render("/hobs", "working", extra));

it("shows a working hob's reported percent, bar and step on its card", () => {
  const busy = workingCard(reported(12, 60));
  expect(busy).toContain('<span class="hb-now-percent"> 60%</span>');
  expect(busy).toMatch(/<span class="hb-progress-bar" role="progressbar" aria-label="Fern&#x27;s progress" aria-valuemin="0" aria-valuemax="100" aria-valuenow="60"><i style="width:60%"><\/i><\/span>/);
  // The hob's words are plain text and isolated; the card already names the hob.
  expect(busy).toMatch(/<span class="hb-progress-note"><bdi>Comparing \u202Ethree pricing pages<\/bdi> <span class="hb-progress-age">· updated 12s ago<\/span><\/span>/);
});

it("shows the step without a bar when the hob gives no percent", () => {
  const busy = workingCard(reported(40));
  expect(busy).not.toContain('role="progressbar"');
  expect(busy).not.toContain("hb-now-percent");
  expect(busy).toContain("<bdi>Comparing \u202Ethree pricing pages</bdi>");
});

it("drops a stale report's percent and says how long the hob has been quiet", () => {
  const busy = workingCard(reported(6 * 60, 60));
  expect(busy).not.toContain('role="progressbar"');
  expect(busy).not.toContain("hb-now-percent");
  expect(busy).toMatch(/<span class="hb-progress-note stale">.*no update for 6m<\/span>/s);
});

it("puts a working hob's fresh report under its name in the hob list", () => {
  const list = (extra: Partial<Snapshot>) => render("/bots/bracken", "working", extra).match(/<nav class="hb-channel-list"[^>]*>(.*?)<\/nav>/s)![1];
  const fresh = list(reported(12, 60));
  expect(fresh).toMatch(/aria-label="Fern, working, lead" aria-describedby="[^"]+-fern-progress"/);
  expect(fresh).toMatch(/<span class="hb-channel-status" id="[^"]+-fern-progress"><span class="sr-only">Working · <\/span><bdi>Comparing \u202Ethree pricing pages<\/bdi> <span class="hb-channel-percent">60%<\/span><\/span>/);
  for (const quiet of [list(reported(6 * 60, 60)), list({})]) {
    expect(quiet).not.toContain("hb-channel-status");
    expect(quiet).not.toContain("aria-describedby");
  }
});

it("lists job threads under the hobs in the channel list, which Inbox, Hobs and Schedules leave out", () => {
  const list = render("/bots/bracken", "waiting").replaceAll(" data-discover=\"true\"", "").match(/<nav class="hb-channel-list"[^>]*>(.*?)<\/nav>/s)![1];
  expect(list).toMatch(/<div class="hb-thread-group" role="group" aria-labelledby="([^"]+)"><div class="hb-eyebrow" id="\1">Job threads<\/div>/);
  expect(list).toContain('<a class="hb-thread-row attention" href="/threads/scan"><span class="hb-thread-number">HOB-142</span><span class="hb-thread-title"><bdi dir="auto">Pricing scan</bdi></span><span class="sr-only">, needs you, 1 request</span>');
  for (const route of ["/", "/hobs", "/schedules"]) expect(render(route, "waiting")).not.toContain("hb-thread-row");
});

it("shows every owned waiting decision even when its actor is outside the loaded roster", () => {
  const task = { id: "routine-decision", actor: "bot:off-roster", revision: "8", state: "TASK_APPROVAL_STATE_WAITING", operation: { summary: "Review the prepared invocation" } };
  const page = render("/inbox?filter=needs", "done", {}, "", [task]);
  expect(page).toContain("Review the prepared invocation");
  expect(page).toContain('id="needs-routine-decision"');
  expect(page).toMatch(review);
  expect(render("/inbox?filter=needs", "done", {}, "", [{ ...task, state: "TASK_APPROVAL_STATE_READY" }])).not.toContain('id="needs-routine-decision"');
});
