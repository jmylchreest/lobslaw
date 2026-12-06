import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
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
vi.mock("../components/ChatSessions", () => ({ useChatSessions: () => ({ sessions: {} }) }));
vi.mock("../routes/BotRoom", () => ({ BotRoom: () => null }));
vi.mock("../routes/TaskApprovals", () => ({ TaskApprovals: () => null }));
vi.mock("./forms", () => ({ GiveJob: () => null, Schedules: () => null, Settings: () => null, MonitorForm: () => null }));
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
    [{ id: "ours", name: "Hollow Lane workshop", is_default: true }], "user:james", "", "", ""];
  return renderToStaticMarkup(<MemoryRouter initialEntries={[path]}><Hearth/></MemoryRouter>);
}

it("keeps the complete workspace header identical across Home, Inbox, Hobs, Schedules, Settings and Approvals", () => {
  const headers = ["/", "/inbox", "/hobs", "/schedules", "/settings/delivery", "/approvals"].map(path =>
    render(path).match(/<header class="hb-top">.*?<\/header>/s)![0]);
  expect(headers[0]).toContain("Hollow Lane workshop");
  expect(headers[0]).toContain("James");
  expect(headers[0]).toContain("Sample workshop");
  for (const header of headers) expect(header).toBe(headers[0]);
});

it("keeps the rail heartbeat hidden when healthy and shows a stale check without losing Settings", () => {
  const healthy = render("/");
  expect(healthy).not.toContain('class="hb-pulse"');
  expect(healthy).toContain('href="/settings/delivery"');
  const stale = render("/", { ...state, last: "2026-12-06T11:00:00Z" });
  expect(stale).toContain('class="hb-pulse"');
  expect(stale).toContain("Last Hearth check");
  const paused = render("/", { ...state, prefs: { ...state.prefs, checksPaused: true } });
  expect(paused).toContain("Automatic source checks paused.");
  // Resume lives on Schedules, so the rail links there; Schedules says it itself.
  expect(paused.match(/<div class="hb-pulse">.*?<\/div>/s)![0]).toContain('href="/schedules"');
  expect(render("/schedules", { ...state, prefs: { ...state.prefs, checksPaused: true } })).not.toContain('class="hb-pulse"');
});

it("lays pages out the same for every form of a URL the router accepts", () => {
  const layout = (path: string) => render(path).match(/<div class="hb( [^"]*)?">/)![0];
  for (const path of ["/", "/bots/fern", "/bots/fern/", "/Bots/fern"]) expect(layout(path), path).toContain("hb-chat-workspace");
  for (const path of ["/bots/new", "/Bots/New", "/Bots/%6Eew/", "/inbox"]) expect(layout(path), path).not.toContain("hb-chat-workspace");
  for (const path of ["/inbox/delivery-1", "/Inbox/delivery-1/", "/jobs/job-1"]) expect(layout(path), path).toContain("hb-focused");
  // An extra segment is the not-found page, which keeps the workspace header.
  for (const path of ["/inbox/", "/Inbox/delivery-1/not-a-route"]) expect(layout(path), path).not.toContain("hb-focused");
  const coordinatorLink = (path: string) => render(path).match(/<nav class="hb-chat-list".*?<\/nav>/s)![0].match(/<a [^>]*>/)![0];
  for (const path of ["/", "/bots/bracken", "/bots/bracken/", "/bots/%62racken"]) expect(coordinatorLink(path), path).toContain('aria-current="page"');
  expect(coordinatorLink("/inbox")).not.toContain('aria-current="page"');
});

it("shows one Inbox card for repeated deliveries and lets readers open each earlier version", () => {
  const deliveries = [1, 3, 2].map(n => ({ id: `delivery-${n}`, title: "Workshop brief", text: `Result ${n}`, bot: "bracken", team: "ours", date: `2026-12-06T0${n}:00:00Z`, read: false, archived: false, kind: "result", artifact: "report" }));
  const snapshot = { ...state, deliveries };
  const html = render("/inbox", snapshot);
  expect(html.match(/class="hb-mail hb-delivery /g)).toHaveLength(1);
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
  expect(html.match(/class="hb-mail hb-delivery /g)).toHaveLength(1);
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
