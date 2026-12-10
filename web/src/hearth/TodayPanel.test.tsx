import { afterEach, beforeEach, expect, it, vi } from "vitest";
import fixtureJSON from "./contracts.fixture.json?raw";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import type { Bot, InboxItem, TaskApproval } from "../api";
import type { DailyAgenda, Delivery, Job, Routine, Snapshot } from "./model";
import { ApprovalDrawerProvider } from "./ApprovalDrawer";
import { CALENDAR_GUIDE, comingUp, TodayPanel, TodaySheet, underway, useTodayPanelVisibility } from "./TodayPanel";

const calendar = vi.hoisted(() => ({
  agenda: undefined as undefined | DailyAgenda,
  error: null as Error | null,
}));
vi.mock("../components/ui", () => ({
  useLoad: () => ({
    data: calendar.agenda && { day: new Intl.DateTimeFormat("en-CA", { timeZone: "UTC", dateStyle: "short" }).format(Date.now()), zone: "UTC", agenda: calendar.agenda },
    loading: !calendar.agenda && !calendar.error, error: calendar.error, reload: async () => {},
  }),
}));

const chat = vi.hoisted(() => ({ sessions: {} as Record<string, { busy: boolean; messages: { id: string }[] }>, send: async () => {} }));
vi.mock("../components/ChatSessions", () => ({ useChatSessions: () => chat }));

const now = Date.parse("2026-12-09T12:00:00Z");
const bots = [{ id: "bracken", display_name: "Bracken" }, { id: "fern", display_name: "Fern" }] as Bot[];
const job = (id: string, fields: Partial<Job> = {}): Job => ({ id, title: id, outcome: "", bot: "fern", team: "ours", context: "", formats: [], created: "2026-12-09T11:50:00Z", state: "waiting", ...fields });
const delivery = (id: string, fields: Partial<Delivery> = {}): Delivery => ({ id, title: id, kind: "result", text: "", bot: "fern", team: "ours", date: "2026-12-09T08:05:00Z", read: false, archived: false, ...fields });
const routine = (id: string, next: string, fields: Partial<Routine> = {}): Routine => ({ id, title: id, outcome: "", bot: "fern", team: "ours", context: "", formats: [], cadence: "daily", time: "06:30", timezone: "UTC", paused: false, next, ...fields });
const work = (id: string, fields: Partial<InboxItem> = {}): InboxItem => ({ id, recipient: "fern", sender: "bot:bracken", kind: "task", status: "claimed", subject: id, priority: 0, attempts: 0, origin_turn_id: "turn-1", created_at: "2026-12-09T11:00:00Z", ...fields });
const snapshot = (fields: Partial<Snapshot> = {}): Snapshot => ({ jobs: [], artifacts: [], deliveries: [], schedules: [], monitors: [], notes: {}, prefs: { timezone: "UTC", sound: false, quietStart: "", quietEnd: "", checksPaused: false }, last: "", demo: false, now: new Date(now).toISOString(), ...fields });

function panel(state = snapshot(), { approvals = [] as TaskApproval[], prompts = [] as { id: string; bot: string; reason: string }[], activity = [] as InboxItem[], refresh, drawer = false }: { approvals?: TaskApproval[]; prompts?: { id: string; bot: string; reason: string }[]; activity?: InboxItem[]; refresh?: () => void; drawer?: boolean } = {}) {
  const today = <TodayPanel state={state} bots={bots} team="ours" approvals={approvals} activity={activity} prompts={prompts} lead="bracken" refresh={0} onRefresh={refresh} headingId="today" />;
  return renderToStaticMarkup(<MemoryRouter>
    {drawer ? <ApprovalDrawerProvider decideSample={async () => {}} announce={() => {}} botName={id => id} threadPath={id => `/bots/${id}`}>{today}</ApprovalDrawerProvider> : today}
  </MemoryRouter>);
}
const section = (html: string, id: string) => html.match(new RegExp(`<section[^>]*aria-labelledby="${id}"[^>]*>(.*?)</section>`, "s"))![0];

beforeEach(() => {
  const values = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => values.set(key, value),
    removeItem: (key: string) => values.delete(key),
  });
  vi.useFakeTimers();
  vi.setSystemTime(now);
  calendar.agenda = { events: [], complete: true, timezone: "UTC" };
  calendar.error = null;
});
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

it("keeps the brief's stored preference, so a hidden brief stays hidden as a panel", () => {
  localStorage.setItem(`hob-daily-brief:${JSON.stringify(["alice", "ours"])}`, "hidden");
  let visible = true;
  let setVisible: (value: boolean) => void = () => {};
  function Probe({ user }: { user: string }) {
    [visible, setVisible] = useTodayPanelVisibility(user, "ours");
    return null;
  }
  renderToStaticMarkup(<Probe user="alice" />);
  expect(visible).toBe(false);
  renderToStaticMarkup(<Probe user="bob" />);
  expect(visible).toBe(true);
  setVisible(false);
  expect(localStorage.getItem(`hob-daily-brief:${JSON.stringify(["bob", "ours"])}`)).toBe("hidden");
  setVisible(true);
  expect(localStorage.getItem(`hob-daily-brief:${JSON.stringify(["bob", "ours"])}`)).toBeNull();
});

it("shows the panel when browser storage is unavailable", () => {
  vi.stubGlobal("localStorage", { getItem: () => { throw new Error("unavailable"); }, setItem: () => { throw new Error("unavailable"); } });
  let visible = false;
  let setVisible: (value: boolean) => void = () => {};
  function Probe() {
    [visible, setVisible] = useTodayPanelVisibility("alice", "ours");
    return null;
  }
  renderToStaticMarkup(<Probe />);
  expect(visible).toBe(true);
  expect(() => setVisible(false)).not.toThrow();
});

it("says plainly when the day is empty", () => {
  const html = panel();
  expect(html).toMatch(/<aside class="hb-today" aria-labelledby="today"><header class="hb-today-head"><h2 id="today" tabindex="-1">Today<\/h2>/);
  expect(html).toContain("Nothing needs you.");
  expect(html).not.toContain("has-requests");
  expect(html).toContain("Nothing running.");
  expect(html).toContain("Nothing delivered in the last day.");
  expect(html).toContain("No events on your selected calendars today.");
  expect(section(html, "today-coming")).toMatch(/No schedules yet\.<\/p><a class="hb-btn ghost sm" href="\/schedules\/new"[^>]*>New schedule<\/a>/);
});

it("puts what needs you first, with one action each, and folds the rest", () => {
  const state = snapshot({ demo: true, jobs: [job("pricing-scan", { title: "Competitor pricing scan", task: "sample" }), job("elsewhere", { team: "theirs" })] });
  const approvals: TaskApproval[] = [
    { id: "task-1", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: "2026-12-09T11:00:00Z", operation: { summary: "Open the notebook" } } as TaskApproval,
    { id: "task-2", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN", createdAt: "2026-12-09T10:00:00Z" } as TaskApproval,
    { id: "foreign", actor: "bot:willow", revision: "1", state: "TASK_APPROVAL_STATE_WAITING" } as TaskApproval,
  ];
  const html = panel(state, { approvals, prompts: [{ id: "p1", bot: "bracken", reason: "May I send it?" }] });
  const needs = section(html, "[^\"]*");
  expect(needs).toContain('class="hb-today-card hb-today-needs has-requests"');
  expect(needs).toMatch(/>May I send it\?<\/strong>.*?href="\/bots\/bracken"[^>]*>Answer<\/a>/s);
  expect(needs).toMatch(/>Fern wants to open Sample notebook<\/strong><small>Read-only, for Competitor pricing scan only\. The job is paused\.<\/small>/);
  // Outside the Hearth there is no drawer, so Review falls back to the page that decides.
  expect(needs).toMatch(/href="\/jobs\/pricing-scan"[^>]*>Review<\/a>/);
  expect(needs).toMatch(/>Fern needs your approval<\/strong><small>Open the notebook\. The task is paused until you decide\.<\/small>.*?href="\/approvals\/task-1"[^>]*>Review<\/a>/s);
  expect(needs).not.toContain("elsewhere");
  expect(needs).not.toContain("task-2");
  expect(needs).toContain("Show 1 more");
  expect(needs).toMatch(/<h3[^>]*>Needs you<\/h3><span>4<\/span>/);
});

it("lists what is running, naming the current step of work the lead handed out as its job card does, and leaves what waits on you to Needs you", () => {
  const state = snapshot({ jobs: [
    job("report", { title: "Support report", state: "working" }),
    job("queued", { title: "Queued scan", state: "queued", bot: "bracken" }),
    job("waits", { state: "waiting" }),
    job("done", { state: "delivered" }),
    job("theirs", { state: "working", team: "theirs" }),
  ] });
  const activity = [
    work("check", { subject: "Check the notebook", status: "done" }),
    work("write", { subject: "Write it up", created_at: "2026-12-09T11:05:00Z" }),
    work("finished", { origin_turn_id: "turn-2", status: "done" }),
    work("blocked", { origin_turn_id: "turn-3", task_id: "task-1" }),
  ];
  const approvals = [{ id: "task-1", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING" } as TaskApproval];
  expect(underway(state, "ours", "bracken", ["bracken", "fern"], activity, approvals)).toEqual([
    { id: "report", bot: "fern", title: "Support report", to: "/jobs/report" },
    { id: "queued", bot: "bracken", title: "Queued scan", to: "/jobs/queued" },
    { id: "turn-1", bot: "fern", title: "Write it up", to: "/", step: "Step 2 of 2" },
  ]);
});

it("shows each running job with its portrait and, for handed-out work, its current step in one clean name", () => {
  const html = section(panel(snapshot({ jobs: [job("report", { title: "Support report", state: "working" })] }),
    { activity: [work("check", { subject: "Check the notebook", status: "done" }), work("write", { subject: "Write it up" })] }), "today-underway");
  expect(html).toMatch(/<h3 id="today-underway" class="hb-eyebrow">Underway<\/h3>/);
  expect(html).toMatch(/href="\/jobs\/report"[^>]*><img[^>]*width="20"[^>]*><span class="grow">Support report<\/span><\/a>/);
  expect(html).toMatch(/<a aria-label="Write it up, step 2 of 2" href="\/"[^>]*><img[^>]*><span class="grow">Write it up<\/span><span class="hb-today-steps">Step 2 of 2<\/span><\/a>/);
  // A percent and its bar wait until a hob reports one.
  expect(html).not.toContain("progressbar");
});

it("adds a fresh reported percent and its bar to running work, by job or by the turn that handed it out", () => {
  const updated = (seconds: number) => new Date(now - seconds * 1000).toISOString();
  const progress = [
    { turn: "turn-1", bot: "bracken", team: "ours", step: "Pip is writing it up", percent: 70, updated: updated(5) },
    { task: "task-9", job: "report", bot: "fern", team: "ours", step: "Reading the queue", percent: 40, updated: updated(6 * 60) },
  ];
  const state = snapshot({ jobs: [job("report", { title: "Support report", state: "working" })], progress });
  const activity = [work("check", { subject: "Check the notebook", status: "done" }), work("write", { subject: "Write it up" })];
  expect(underway(state, "ours", "bracken", ["bracken", "fern"], activity, [])).toEqual([
    { id: "report", bot: "fern", title: "Support report", to: "/jobs/report" },
    { id: "turn-1", bot: "fern", title: "Write it up", to: "/", step: "Step 2 of 2", percent: 70 },
  ]);
  const html = section(panel(state, { activity }), "today-underway");
  expect(html).toMatch(/<a aria-label="Write it up, step 2 of 2, 70%" href="\/"[^>]*><img[^>]*><span class="grow">Write it up<\/span><span class="hb-today-steps">70%<\/span><\/a><span class="hb-progress-bar" role="progressbar" aria-label="Write it up progress" aria-valuemin="0" aria-valuemax="100" aria-valuenow="70">/);
  // The support report's progress is stale, so it keeps no percent or bar.
  expect(html.match(/role="progressbar"/g)).toHaveLength(1);
});

it("lists the last day's deliveries newest first, marking unread ones", () => {
  const state = snapshot({ deliveries: [
    delivery("brief", { title: "Workshop brief", date: "2026-12-09T08:05:00Z" }),
    delivery("faq", { title: "What people keep asking us", date: "2026-12-09T07:35:00Z", read: true }),
    delivery("old", { title: "Last week", date: "2026-12-07T07:00:00Z" }),
    delivery("archived", { title: "Archived", archived: true }),
    delivery("foreign", { title: "Theirs", team: "theirs" }),
  ] });
  const delivered = section(panel(state), "today-delivered");
  expect(delivered).toMatch(/aria-label="All deliveries" href="\/inbox"[^>]*>All<\/a>/);
  expect([...delivered.matchAll(/href="\/inbox\/([^"]+)"/g)].map(match => match[1])).toEqual(["brief", "faq"]);
  expect(delivered).toMatch(/class="unread" href="\/inbox\/brief"[^>]*>.*?Workshop brief<span class="sr-only">, unread<\/span>/);
  expect(delivered).toMatch(/<a href="\/inbox\/faq"[^>]*><span class="hb-today-dot"/);
});

// Real server output for each reason, shared with internal/google/calendar/contracts_test.go.
const agendas = (JSON.parse(fixtureJSON) as { dailyAgenda: Record<"notConfigured" | "noCalendars" | "partial", DailyAgenda> }).dailyAgenda;

it("offers the calendar guide when calendar isn't connected, and a retry when it can't load", () => {
  calendar.agenda = agendas.notConfigured;
  const unavailable = section(panel(), "today-calendar");
  expect(unavailable).toContain("Connect Google Calendar and today’s meetings appear here.");
  expect(unavailable).not.toContain("Calendar isn’t connected on this node.");
  expect(unavailable).toContain(`href="${CALENDAR_GUIDE}" target="_blank" rel="noopener noreferrer">Connect calendar</a>`);
  expect(CALENDAR_GUIDE).toMatch(/docs\/docs\/features\/google-calendar\.md$/);

  calendar.agenda = agendas.noCalendars;
  expect(section(panel(), "today-calendar")).toContain(">Connect calendar</a>");

  // The reason decides, not the wording: the same warning without a reason is not a missing connection.
  calendar.agenda = { ...agendas.notConfigured, reason: undefined };
  expect(section(panel(), "today-calendar")).not.toContain("Connect calendar");

  // A calendar that failed leaves the agenda incomplete: with events they're listed under the warning, without any it's a failure.
  calendar.agenda = agendas.partial;
  const listed = section(panel(), "today-calendar");
  expect(listed).toContain("Some calendar data was unavailable.");
  expect(listed).toContain("Design review");
  expect(listed).not.toContain("Connect calendar");
  for (const empty of [{ ...agendas.partial, events: [] }, { events: [], complete: false, timezone: "UTC" }]) {
    calendar.agenda = empty;
    const failed = section(panel(), "today-calendar");
    expect(failed).toContain('role="alert"><p>Some calendar data was unavailable.</p>');
    expect(failed).not.toContain("Connect calendar");
  }

  calendar.agenda = undefined;
  calendar.error = new Error("could not load the selected agenda calendars");
  const failed = section(panel(), "today-calendar");
  expect(failed).toContain('role="alert"><p>Calendar couldn’t be refreshed.</p>');
  expect(failed).toContain(">Try again</button>");
  expect(failed).not.toContain("Connect calendar");

  calendar.error = null;
  calendar.agenda = { events: [{ title: "Workshop planning", start: "2026-12-09T14:00:00Z", allDay: false, calendar: "Work", link: "https://calendar.google.com/calendar/event?eid=example" }], complete: true, timezone: "UTC" };
  expect(section(panel(), "today-calendar")).toMatch(/14:00<\/time><span class="grow"><a href="https:\/\/calendar.google.com\/calendar\/event\?eid=example"[^>]*>Workshop planning<\/a><small> · Work<\/small>/);
});

it("lists the next schedule runs in this workshop only", () => {
  const state = snapshot({ schedules: [
    routine("later", "2026-12-10T06:30:00Z", { title: "Daily pricing check" }),
    routine("sooner", "2026-12-09T18:00:00Z", { title: "Evening summary", bot: "bracken" }),
    routine("paused", "2026-12-09T13:00:00Z", { paused: true }),
    routine("theirs", "2026-12-09T13:00:00Z", { team: "theirs" }),
    routine("unset", "0001-01-01T00:00:00Z"),
  ] });
  expect(comingUp(state, "ours").map(run => run.id)).toEqual(["sooner", "later"]);
  const coming = section(panel(state), "today-coming");
  expect(coming.indexOf("Evening summary · Bracken")).toBeLessThan(coming.indexOf("Daily pricing check · Fern"));
  expect(coming).not.toContain("paused");
  expect(coming).not.toContain("theirs");
});

it("gives the sheet its own Catch me up, and only the sheet", () => {
  expect(panel()).not.toContain("Catch me up");
  const sheet = panel(snapshot(), { refresh: () => {} });
  expect(sheet).toMatch(/role="status">Checking the workshop…<\/span><button type="button" class="hb-btn hb-head-btn hb-catch-up" aria-busy="true">Catch me up<\/button>/);
});

it("renders the sheet as a dialog named by the panel's heading, with a close button", () => {
  const html = renderToStaticMarkup(<MemoryRouter><TodaySheet onClose={() => {}}>{heading => <h2 id={heading}>Today</h2>}</TodaySheet></MemoryRouter>);
  const [, labelledBy] = html.match(/<dialog class="hb-today-sheet" aria-labelledby="([^"]+)">/)!;
  expect(html).toContain(`<h2 id="${labelledBy}">Today</h2>`);
  expect(html).toContain('aria-label="Close Today"');
  expect(html.indexOf("Close Today")).toBeLessThan(html.indexOf("<h2"));
});

it("answers only the sample in one click and opens a real task's review in the drawer", () => {
  const state = snapshot({ demo: true, jobs: [job("pricing-scan", { title: "Competitor pricing scan", task: "sample" })] });
  const approvals = [{ id: "task-1", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: "2026-12-09T11:00:00Z", operation: { summary: "Open the notebook" } } as TaskApproval];
  const needs = section(panel(state, { approvals, drawer: true }), "[^\"]*");
  expect(needs.match(/>Approve once</g)).toHaveLength(1);
  expect(needs.match(/>Deny</g)).toHaveLength(1);
  expect(needs).toMatch(/Fern needs your approval<\/strong>.*?<button type="button" class="hb-btn primary" aria-haspopup="dialog"[^>]*>Review<\/button>/s);
  // A real task with no sample job: nothing to approve here at all.
  const real = section(panel(snapshot(), { approvals, drawer: true }), "[^\"]*");
  expect(real).not.toContain("Approve once");
  expect(real).not.toContain(">Deny<");
  expect(real).toContain('aria-haspopup="dialog"');
});
