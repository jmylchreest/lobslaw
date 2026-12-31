import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { morePages } from "../frame/page";
import { pages } from "../pages";
import { Hearth } from "./Hearth";
import { MoreSheet } from "./MoreSheet";
import { AccountMenu, sessionName } from "./WorkspaceIdentity";
import type { Routine, Snapshot } from "./model";

const harness = vi.hoisted(() => ({ index: 0, values: [] as unknown[] }));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useState: (initial: unknown) => {
    const index = harness.index++;
    return [index in harness.values ? harness.values[index] : typeof initial === "function" ? initial() : initial, vi.fn()];
  },
}));
vi.mock("../components/ChatSessions", () => ({ useChatSessions: () => ({ sessions: {} }), useChatAsks: () => ({}), useChatReports: () => ({ reports: {}, attach: () => {} }) }));
vi.mock(import("../routes/BotRoom"), async importOriginal => ({ ...await importOriginal(), BotRoom: () => null }));
vi.mock("../routes/TaskApprovals", () => ({ TaskApprovals: () => null }));
vi.mock("./forms", async importOriginal => ({ ...await importOriginal(), GiveJob: () => null, Settings: () => null, MonitorForm: () => null }));
vi.mock("./ScheduleReceiptCard", () => ({ ScheduleReceiptCard: () => null, useScheduleReceipts: () => ({ receipts: [] }) }));

const state = {
  jobs: [], artifacts: [], deliveries: [], schedules: [], monitors: [], demo: true,
  last: "2026-12-06T12:00:00Z", prefs: { timezone: "UTC" },
} as unknown as Snapshot;

beforeEach(() => {
  vi.stubGlobal("localStorage", { getItem: () => null });
  vi.useFakeTimers();
  vi.setSystemTime(new Date(state.last));
});
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

function render(path: string, snapshot = state) {
  harness.index = 0;
  harness.values = [false, [], [], snapshot,
    [{ id: "bracken", display_name: "Bracken", enabled: true, is_coordinator: true, group_id: "ours" }],
    [{ id: "ours", name: "Hollow Lane workshop", is_default: true }], "user:james", "e.e. Hollow", "", "", ""];
  return renderToStaticMarkup(<MemoryRouter initialEntries={[path]}><Hearth pages={pages}/></MemoryRouter>);
}

it("keeps the brand, workshop and account in the header, identical across Home, Inbox, Team, Schedules, Settings and Approvals", () => {
  const pages = ["/", "/inbox", "/hobs", "/schedules", "/settings/delivery", "/approvals"].map(path => render(path));
  const brands = pages.map(html => html.match(/<div class="hb-brand">.*?<nav /s)![0]);
  expect(brands[0]).toContain('aria-label="Hob home"');
  expect(brands[0]).toContain("Hollow Lane workshop");
  for (const brand of brands) expect(brand).toBe(brands[0]);
  const accounts = pages.map(html => html.match(/<div class="hb-account">.*?<\/header>/s)![0]);
  // The session's display name, as the operator wrote it.
  expect(accounts[0]).toContain('aria-label="e.e. Hollow, account menu"');
  for (const account of accounts) expect(account).toBe(accounts[0]);
  // The shortcut glyph stays out of the jump field's name.
  expect(pages[0]).toMatch(/<span>Jump to job, hob or file<\/span><kbd aria-hidden="true">/);
  // Phones show the same controls in their own header, so desktop renders no second copy.
  expect(pages[0]).not.toContain('<header class="hb-top">');
});

it("keeps Settings, Help, the sample label and the workshop switcher in the account menu", () => {
  const menu = (demo: boolean) => {
    harness.index = 0;
    harness.values = [true];
    return renderToStaticMarkup(<MemoryRouter><AccountMenu settled={async () => {}} name="James" demo={demo} groups={[{ id: "ours", name: "Hollow Lane workshop" }, { id: "theirs", name: "Mill workshop" }] as never} team={{ id: "ours", name: "Hollow Lane workshop" } as never} onGroupChange={vi.fn()}/></MemoryRouter>);
  };
  const sample = menu(true);
  expect(sample).toContain('aria-expanded="true"');
  expect(sample).toContain('<li class="hb-account-name">James</li>');
  expect(sample).toMatch(/href="\/settings\/delivery"[^>]*>.*?Settings<\/a>/s);
  expect(sample).toMatch(/href="https:\/\/github\.com\/[^"]*HEARTH\.md" target="_blank" rel="noopener noreferrer">.*?Help/s);
  expect(sample).toContain('<li class="hb-account-workshop">');
  expect(sample).toContain('aria-label="Workshop"');
  expect(sample).toContain('<li class="hb-account-demo">Sample workshop</li>');
  expect(sample).not.toContain("Sign out");
  const real = menu(false);
  expect(real).toContain("Sign out");
  expect(real).not.toContain("Sample workshop");
});

it("counts what needs you and what is unread on Inbox, keeping the tab named for its section", () => {
  const deliveries = [{ id: "d1", title: "Brief", text: "x", bot: "bracken", team: "ours", date: state.last, read: false, archived: false, kind: "result" }];
  const jobs = [{ id: "scan", bot: "bracken", team: "ours", state: "waiting", title: "Scan", created: state.last }];
  const html = render("/", { ...state, deliveries, jobs } as unknown as Snapshot);
  const link = (path: string) => html.match(new RegExp(`<a [^>]*href="${path}"[^>]*>.*?</a>`, "s"))![0];
  expect(link("/hobs")).not.toContain("hb-tab-count");
  expect(link("/inbox")).toMatch(/<span class="hb-tab-count attention" id="[^"]+">1<span class="sr-only"> needs you<\/span><\/span>/);
  expect(link("/inbox")).toMatch(/<span class="hb-tab-count" id="[^"]+">1<span class="sr-only"> unread<\/span><\/span>/);
  const inbox = link("/inbox"), name = inbox.match(/aria-labelledby="([^"]+)"/)![1], meta = inbox.match(/aria-describedby="([^"]+)"/)![1].split(" ");
  expect(inbox).toContain(`id="${name}">Inbox</span>`);
  expect(meta).toHaveLength(2);
  for (const id of meta) expect(inbox).toContain(`id="${id}"`);
  expect(render("/").match(/<a [^>]*href="\/inbox"[^>]*>/)![0]).not.toContain("aria-describedby");
});

it("says how many hobs a working lead is coordinating", () => {
  harness.index = 0;
  const item = (id: string, recipient: string, status: string) => ({ id, recipient, sender: "bot:bracken", subject: id, kind: "task", status, priority: 0, attempts: 1 });
  const bots = [{ id: "bracken", display_name: "Bracken", enabled: true, is_coordinator: true, group_id: "ours" },
    { id: "fern", display_name: "Fern", enabled: true, group_id: "ours" }, { id: "pip", display_name: "Pip", enabled: true, group_id: "ours" }];
  harness.values = [false, [], [item("a", "fern", "claimed"), item("b", "pip", "waiting"), item("c", "pip", "claimed"), item("d", "bracken", "claimed"), item("e", "fern", "done")],
    state, bots, [{ id: "ours", name: "Hollow Lane workshop", is_default: true }], "user:james", "James", "", "", ""];
  const html = renderToStaticMarkup(<MemoryRouter initialEntries={["/"]}><Hearth pages={pages}/></MemoryRouter>);
  expect(html.match(/<nav class="hb-channel-list".*?<\/nav>/s)![0]).toContain('aria-label="Bracken, coordinating 2 hobs, lead"');
});

it("gives each hob a status ring, a spoken status and a count of what it is waiting on", () => {
  const html = render("/", { ...state, jobs: [{ id: "scan", bot: "bracken", team: "ours", state: "waiting", title: "Scan", created: state.last }] } as unknown as Snapshot);
  const row = html.match(/<nav class="hb-channel-list".*?<\/nav>/s)![0];
  expect(row).toContain('class="active attention" aria-current="page"');
  expect(row).toContain('class="hb-ring attention" aria-hidden="true"');
  expect(row).toContain('aria-label="Bracken, needs you, 1 request"');
  expect(row).toContain('<span class="hb-count">1</span>');
  expect(row).not.toContain("hb-channel-role");
  const idle = render("/").match(/<nav class="hb-channel-list".*?<\/nav>/s)![0];
  expect(idle).toContain('aria-label="Bracken, available, lead"');
  expect(idle).toContain('<span class="hb-channel-role">lead</span>');
  // Job threads arrive with their own change, so the list holds only Hobs for now.
  expect(idle).not.toContain("Job threads");
});

it("keeps the channel list heartbeat hidden when healthy and shows a stale check with a way to Settings", () => {
  const healthy = render("/");
  expect(healthy).not.toContain('class="hb-pulse"');
  const stale = render("/", { ...state, last: "2026-12-06T11:00:00Z" });
  expect(stale).toContain("Last Hearth check");
  expect(stale.match(/<div class="hb-pulse">.*?<\/div>/s)![0]).toContain('href="/settings/delivery"');
  const paused = render("/", { ...state, prefs: { ...state.prefs, checksPaused: true } });
  expect(paused).toContain("Automatic source checks paused.");
  // Resume lives on Schedules, so the channel list links there; Schedules says it itself.
  expect(paused.match(/<div class="hb-pulse">.*?<\/div>/s)![0]).toContain('href="/schedules"');
  expect(render("/schedules", { ...state, prefs: { ...state.prefs, checksPaused: true } })).not.toContain('class="hb-pulse"');
});

it("lays pages out the same for every form of a URL the router accepts", () => {
  const layout = (path: string) => render(path).match(/<div class="hb( [^"]*)?" data-theme="light">/)![0];
  for (const path of ["/", "/bots/fern", "/bots/fern/", "/Bots/fern"]) expect(layout(path), path).toContain("hb-chat-workspace");
  for (const path of ["/bots/new", "/Bots/New", "/Bots/%6Eew/", "/inbox"]) expect(layout(path), path).not.toContain("hb-chat-workspace");
  for (const path of ["/inbox/delivery-1", "/Inbox/delivery-1/", "/jobs/job-1"]) expect(layout(path), path).toContain("hb-focused");
  // An extra segment is the not-found page, which keeps the workspace header.
  for (const path of ["/inbox/", "/Inbox/delivery-1/not-a-route"]) expect(layout(path), path).not.toContain("hb-focused");
  const coordinatorLink = (path: string) => render(path).match(/<nav class="hb-channel-list".*?<\/nav>/s)![0].match(/<a [^>]*>/)![0];
  for (const path of ["/", "/bots/bracken", "/bots/bracken/", "/bots/%62racken"]) expect(coordinatorLink(path), path).toContain('aria-current="page"');
  expect(coordinatorLink("/threads")).not.toContain('aria-current="page"');
  // Only chat and job threads keep the hob list; every other page fills the width under the header.
  for (const path of ["/inbox", "/inbox/delivery-1", "/hobs", "/hobs/fern", "/schedules", "/schedules/new", "/schedules/monitor", "/artifacts", "/settings/delivery", "/approvals", "/learned", "/inbox/delivery-1/not-a-route"]) expect(render(path), path).not.toContain('class="hb-channel-list"');
  for (const path of ["/", "/bots/fern", "/threads", "/threads/scan", "/jobs/job-1"]) expect(render(path), path).toContain('class="hb-channel-list"');
});

it("shows one Inbox card for repeated deliveries and lets readers open each earlier version", () => {
  const deliveries = [1, 3, 2].map(n => ({ id: `delivery-${n}`, title: "Workshop brief", text: `Result ${n}`, bot: "bracken", team: "ours", date: `2026-12-06T0${n}:00:00Z`, read: false, archived: false, kind: "result", artifact: "report" }));
  const snapshot = { ...state, deliveries };
  const html = render("/inbox", snapshot);
  expect(html.match(/class="hb-inbox-row[ "]/g)).toHaveLength(1);
  expect(html).toContain("Workshop brief · 3 versions");
  expect(html).toContain("Result 3");
  for (const n of [1, 2, 3]) expect(html).toContain(`href="/inbox/delivery-${n}"`);
  expect(render("/inbox/delivery-1", snapshot)).toContain("Result 1");
});

it("shows the same grouped card on the Unread tab when only an older version is unread", () => {
  const deliveries = [
    { id: "v1", title: "Workshop brief", text: "Old result", bot: "bracken", team: "ours", date: "2026-12-06T09:00:00Z", read: false, archived: false, kind: "result", artifact: "report" },
    { id: "v2", title: "Workshop brief", text: "New result", bot: "bracken", team: "ours", date: "2026-12-06T10:00:00Z", read: true, archived: false, kind: "result", artifact: "report" },
  ];
  const html = render("/inbox?filter=unread", { ...state, deliveries });
  expect(html.match(/class="hb-inbox-row[ "]/g)).toHaveLength(1);
  expect(html).toContain("Workshop brief · 2 versions");
  expect(html).toContain("New result");
  expect(html).not.toContain("Old result");
});

it("reads, archives and links a group's versions as one, keeping the current filter", () => {
  const deliveries = [
    { id: "v1", title: "Workshop brief", text: "Old result", bot: "bracken", team: "ours", date: "2026-12-06T09:00:00Z", read: false, archived: true, kind: "result", artifact: "report" },
    { id: "v2", title: "Workshop brief", text: "New result", bot: "bracken", team: "ours", date: "2026-12-06T10:00:00Z", read: true, archived: true, kind: "result", artifact: "report" },
  ];
  const html = render("/inbox/v2?filter=archived", { ...state, deliveries });
  expect(html).toContain('aria-label="Mark read"');
  expect(html).toContain('href="/inbox/v1?filter=archived"');
  expect(html).toContain('href="/inbox/v2?filter=archived"');
});

it("gives an unknown address a page that leads home and to Files", () => {
  const page = render("/no-such-page").match(/<section class="hb-gate-card".*?<\/section>/s)![0];
  expect(page).toMatch(/<h1[^>]*>Nothing here<\/h1>/);
  expect(page).toMatch(/<a class="hb-btn primary" href="\/"[^>]*>Go home<\/a>/);
  expect(page).toMatch(/<a class="hb-btn" href="\/artifacts"[^>]*>Look in Files<\/a>/);
});

it("shows a display name as written and tidies only an id", () => {
  expect(sessionName({ user_id: "user:james", display_name: "e.e. cummings" })).toBe("e.e. cummings");
  expect(sessionName({ user_id: "user:james", display_name: "user: studios" })).toBe("user: studios");
  expect(sessionName({ user_id: "user:james" })).toBe("James");
  harness.index = 0;
  harness.values = [];
  const sheet = renderToStaticMarkup(<MemoryRouter><MoreSheet name="e.e. cummings" demo={false} places={morePages(pages)} onClose={vi.fn()} onSearch={vi.fn()}/></MemoryRouter>);
  expect(sheet).toContain("Signed in as e.e. cummings");
});

it("shows a schedule's run history newest first, links its job and marks runs by hand", () => {
  const withHistory = (history?: Routine["history"]) => render("/schedules", {
    ...state,
    jobs: [{ id: "job-9", bot: "bracken", team: "ours", state: "done", title: "Daily brief", created: "2026-12-06T11:30:00Z" }],
    schedules: [{ id: "brief", title: "Daily brief", outcome: "A note to the workshop", bot: "bracken", team: "ours", context: "", formats: [],
      cadence: "daily", time: "08:00", timezone: "UTC", paused: false, next: "2026-12-07T08:00:00Z", status: "Queued", history }],
  } as unknown as Snapshot);
  const html = withHistory([
    { at: "2026-12-06T11:30:00Z", outcome: "Queued", job: "job-9" },
    { at: "2026-12-05T08:00:00Z", outcome: "Skipped; the previous run is still running", manual: true },
    { at: "2026-12-04T08:00:00Z", outcome: "Queued", job: "job-pruned" },
  ]);
  const rows = html.match(/<details class="hb-schedule-history">.*?<\/details>/s)![0];
  expect(rows).toContain("Run history");
  expect(rows).toContain("Queued");
  expect(rows).toContain("Skipped; the previous run is still running");
  expect(rows).toContain("by hand");
  // The server lists history newest first, and the page keeps that order.
  expect(rows.indexOf("Queued")).toBeLessThan(rows.indexOf("Skipped"));
  expect(html).toContain('href="/jobs/job-9"');
  // A run whose job the workspace has since pruned keeps its outcome but loses the dead link.
  expect(html).not.toContain("job-pruned");
  expect(rows).toContain("job no longer kept");
  expect(withHistory(undefined)).not.toContain("Run history");
});
