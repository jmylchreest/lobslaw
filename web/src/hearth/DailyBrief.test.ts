import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { ApiError, type Bot, type TaskApproval } from "../api";
import type { Job, Snapshot } from "./model";
import { DailyBrief, inboxDecisions, recentInbox, useDailyBriefVisibility } from "./DailyBrief";
import { inboxSummary } from "./presentation";

const harness = vi.hoisted(() => ({ toggle: undefined as undefined | ((event: { currentTarget: { open: boolean } }) => void) }));

vi.mock("react/jsx-runtime", async original => {
  const actual = await original<typeof import("react/jsx-runtime")>();
  const capture: typeof actual.jsx = (type, props, key) => {
    if (type === "details") harness.toggle = (props as { onToggle?: typeof harness.toggle }).onToggle;
    return actual.jsx(type, props, key);
  };
  return { ...actual, jsx: capture, jsxs: capture };
});
vi.mock("react/jsx-dev-runtime", async original => {
  const actual = await original<typeof import("react/jsx-dev-runtime")>();
  const jsxDEV: typeof actual.jsxDEV = (type, props, key, isStaticChildren, source, self) => {
    if (type === "details") harness.toggle = (props as { onToggle?: typeof harness.toggle }).onToggle;
    return actual.jsxDEV(type, props, key, isStaticChildren, source, self);
  };
  return { ...actual, jsxDEV };
});

beforeEach(() => {
  const values = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => values.set(key, value),
    removeItem: (key: string) => values.delete(key),
  });
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-12-06T12:00:00Z"));
});
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

function renderBrief(state = { prefs: { timezone: "UTC" }, jobs: [], deliveries: [] } as unknown as Snapshot, user = "alice", team = "ours", approvals: TaskApproval[] = [], prompts: { bot: string; reason: string }[] = []) {
  const bots = [{ id: "bracken", display_name: "Bracken" }] as Bot[];
  const sessions = Object.fromEntries(prompts.map(prompt => [prompt.bot, { ask: prompt }]));
  const inbox = inboxSummary(state, team, bots, approvals, sessions);
  const html = renderToStaticMarkup(createElement(MemoryRouter, null, createElement(DailyBrief, { state, bots, user, team, inbox, approvals: inbox.requests, prompts, onDismiss: () => {} })));
  return { html, summary: html.match(/<summary[^>]*>(.*?)<\/summary>/s)![1], open: /<details[^>]* open=""/.test(html), inbox };
}

it("shows the brief once per day and remembers opening separately from dismissal", () => {
  expect(renderBrief().open).toBe(true);
  harness.toggle!({ currentTarget: { open: true } });
  expect(renderBrief().open).toBe(false);
  expect(renderBrief(undefined, "bob").open).toBe(true);
  expect(renderBrief(undefined, "alice", "another").open).toBe(true);
  let visible = false;
  let setVisible: (value: boolean) => void = () => {};
  function Visibility() {
    [visible, setVisible] = useDailyBriefVisibility("alice", "ours");
    return null;
  }
  renderToStaticMarkup(createElement(Visibility));
  expect(visible).toBe(true);
  setVisible(false);
  renderToStaticMarkup(createElement(Visibility));
  expect(visible).toBe(false);
  setVisible(true);
  expect(renderBrief().open).toBe(false);
  vi.setSystemTime(new Date("2026-12-07T12:00:00Z"));
  expect(renderBrief().open).toBe(true);
});

it("can open the brief when browser storage is unavailable", () => {
  vi.stubGlobal("localStorage", {
    getItem: () => { throw new Error("unavailable"); },
    setItem: () => { throw new Error("unavailable"); },
  });
  expect(renderBrief().open).toBe(true);
  expect(() => harness.toggle!({ currentTarget: { open: true } })).not.toThrow();
});

it.each([
  [1, 2, "1 needs you · 2 delivered"],
  [1, 0, "1 needs you"],
  [0, 2, "2 delivered"],
  [0, 0, ""],
] as const)("separates %i decisions from %i recent deliveries and omits zero parts", (needs, delivered, wording) => {
  const state = { prefs: { timezone: "UTC" }, jobs: needs ? [{ id: "job", team: "ours", state: "waiting", task: "linked" }] : [], deliveries: [
    ...Array.from({ length: delivered }, (_, i) => ({ id: String(i), title: `Report ${i}`, bot: "bracken", team: "ours", date: new Date().toISOString() })),
    { id: "old", team: "ours", date: "2026-12-04T12:00:00Z" },
    { id: "future", team: "ours", date: "2026-12-08T12:00:00Z" },
    { id: "archived", team: "ours", date: new Date().toISOString(), archived: true },
    { id: "foreign", team: "theirs", date: new Date().toISOString() },
  ] } as Snapshot;
  const { summary, inbox } = renderBrief(state);
  expect(inbox.needsYou).toBe(needs);
  expect(summary).not.toMatch(/inbox items|0 needs you|0 delivered/);
  if (wording) expect(summary).toContain(`<small>${wording}</small>`);
  else expect(summary).not.toContain("<small>");
});

it("uses the header's count for linked approvals, prompts and uncertain jobs", () => {
  const approval = (id: string, actor = "bot:bracken"): TaskApproval => ({ id, actor, revision: "1", state: "TASK_APPROVAL_STATE_WAITING" });
  const state = { prefs: { timezone: "UTC" }, jobs: [
    { id: "job", team: "ours", state: "waiting", task: "linked" },
    { id: "uncertain", team: "ours", state: "uncertain" },
    { id: "foreign", team: "theirs", state: "waiting" },
  ], deliveries: [] } as unknown as Snapshot;
  const { summary, inbox } = renderBrief(state, "alice", "ours", [approval("linked"), approval("separate"), approval("foreign", "bot:other")], [{ bot: "bracken", reason: "An answer please" }]);
  expect(inbox.needsYou).toBe(4);
  expect(summary).toContain(`<small>${inbox.needsYou} needs you</small>`);
});

it("counts a lone uncertain job, which the brief offers for review", () => {
  const state = { prefs: { timezone: "UTC" }, jobs: [{ id: "uncertain", team: "ours", state: "uncertain", title: "Pricing scan" }], deliveries: [] } as unknown as Snapshot;
  const { html, summary } = renderBrief(state);
  expect(summary).toContain("<small>1 needs you</small>");
  expect(html).toContain("Outcome uncertain");
});

it("lists workshop decisions and does not repeat a job's task approval", () => {
  const approval = (id: string): TaskApproval => ({ id, actor: "bot:bracken", revision: "1", state: "TASK_APPROVAL_STATE_WAITING" });
  const jobs = [
    { id: "job", team: "ours", state: "waiting", title: "Review report", task: "linked" },
    { id: "other", team: "elsewhere", state: "waiting", title: "Other workshop" },
  ] as Job[];
  const { waiting } = recentInbox({ jobs } as Snapshot, "ours", Date.now());
  expect(inboxDecisions(waiting, [approval("linked"), approval("unlinked")], [{ bot: "fern", reason: "May I continue?" }]).map(row => row.to))
    .toEqual(["/jobs/job", "/approvals/unlinked", "/bots/fern"]);
});

const calendar = vi.hoisted(() => ({ warning: "Calendar isn’t connected on this node.", error: null as Error | null }));
vi.mock("../components/ui", () => ({
  useLoad: () => ({ data: {
    day: new Intl.DateTimeFormat("en-CA", { timeZone: "UTC", dateStyle: "short" }).format(Date.now()),
    zone: "UTC", agenda: { events: [], complete: false, warning: calendar.warning, timezone: "" },
  }, loading: false, error: calendar.error, reload: async () => {} }),
}));

const brief = () => renderBrief().html;

it("shows a disconnected calendar warning from a successful agenda response", () => {
  expect(brief()).toContain("Calendar isn’t connected on this node.");
  expect(brief()).not.toContain("No events on your selected calendars today.");
});

it("treats a genuinely missing agenda endpoint as a refresh failure", () => {
  calendar.error = new ApiError(404, "not found");
  try { expect(brief()).toContain("Calendar couldn’t be refreshed."); }
  finally { calendar.error = null; }
});


it("names the brief controls accurately and groups deliveries beside the shared answer action", () => {
  const state = { prefs: { timezone: "UTC" }, jobs: [{ id: "question", bot: "bracken", team: "ours", state: "waiting", title: "Check the source" }], deliveries: [
    { id: "first", title: "Workshop brief", kind: "result", artifact: "report", bot: "bracken", team: "ours", date: "2026-12-06T10:00:00Z" },
    { id: "second", title: "Workshop brief", kind: "result", artifact: "report", bot: "bracken", team: "ours", date: "2026-12-06T11:00:00Z" },
  ] } as unknown as Snapshot;
  const { html, summary } = renderBrief(state);
  expect(summary).toContain("Hide brief");
  expect(html).toContain('aria-label="Hide brief until restored in Settings"');
  expect(html).toContain('title="Hide brief until restored in Settings"');
  const changes = html.match(/<section aria-label="Workshop Inbox changes">(.*?)<\/section>/s)![1];
  expect(changes.match(/Workshop brief/g)).toHaveLength(1);
  expect(changes).toContain("Workshop brief · 2 versions");
  expect(changes).toMatch(/class="hb-btn primary hb-answer" href="\/jobs\/question"[^>]*>Answer Bracken/);
});
