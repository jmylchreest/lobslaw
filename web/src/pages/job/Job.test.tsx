import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { Hearth } from "../../hearth/Hearth";
import type { Snapshot } from "../../hearth/model";
import { pages } from "../../pages";

const harness = vi.hoisted(() => ({ index: 0, values: [] as unknown[] }));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useState: (initial: unknown) => {
    const index = harness.index++;
    return [index in harness.values ? harness.values[index] : typeof initial === "function" ? initial() : initial, vi.fn()];
  },
}));
vi.mock("../../components/ChatSessions", () => ({
  useChatSessions: () => ({ sessions: {}, draft: () => {} }), useChatAsks: () => ({}), useChatReports: () => ({ reports: {}, attach: () => {} }),
  useBotChat: () => ({ session: { messages: [], busy: false }, send: vi.fn(), stop: vi.fn(), history: vi.fn(), showsReplies: () => undefined }),
}));
vi.mock("../../components/Composer", () => ({ Composer: ({ label }: { label: string }) => <textarea aria-label={label} /> }));

beforeEach(() => vi.stubGlobal("localStorage", { getItem: () => null }));
afterEach(() => vi.unstubAllGlobals());

const bots = [{ id: "bracken", display_name: "Bracken", enabled: true, is_coordinator: true, group_id: "ours" }, { id: "fern", display_name: "Fern", enabled: true, group_id: "ours" }];
const job = (fields: object = {}) => ({ id: "scan", number: 2, bot: "fern", team: "ours", state: "waiting", task: "task-1", title: "Pricing scan", outcome: "Compare the prices", created: "2026-12-06T12:00:00Z", ...fields });

function render(path: string, fields: object = {}, user = "user:james") {
  const snapshot = { jobs: [job(fields)], artifacts: [], deliveries: [], schedules: [], monitors: [], last: "", now: "", demo: false, prefs: { timezone: "UTC" } } as unknown as Snapshot;
  harness.index = 0;
  harness.values = [false, [], [], snapshot, bots, [{ id: "ours", name: "Hollow Lane workshop", is_default: true }], user, "James", "", "", ""];
  return renderToStaticMarkup(<MemoryRouter initialEntries={[path]}><Hearth pages={pages} /></MemoryRouter>).match(/<main[^>]*>(.*?)<\/main>/s)![1];
}

it("opens the same page from either address", () => {
  const page = render("/jobs/scan");
  expect(page).toBe(render("/threads/scan"));
  expect(page.match(/<h1/g)).toHaveLength(1);
  expect(page).toContain(">Pricing scan</h1>");
  expect(page).toContain("Waiting for you.");
  expect(page).toContain("HOB-2");
  expect(page).toContain('aria-label="Message Fern about this job"');
});

it("never offers a one-click approve for a real request", () => {
  const page = render("/jobs/scan");
  expect(page).toContain(">Review</");
  expect(page).not.toMatch(/>(Approve|Allow|Deny)/);
});

it("offers Stop while a job can still stop, and Start again once it has failed", () => {
  for (const state of ["queued", "working", "waiting"]) expect(render("/jobs/scan", { state }), state).toContain(">Stop this job</button>");
  for (const state of ["failed", "cancelled", "denied"]) {
    const page = render("/jobs/scan", { state, error: "The site did not answer." });
    expect(page, state).toContain(">Start again</button>");
    expect(page, state).not.toContain("Stop this job");
    expect(page).toContain('role="alert">The site did not answer.</p>');
  }
  const done = render("/jobs/scan", { state: "delivered" });
  expect(done).not.toContain("Start again");
  expect(done).toContain("Teach it once");
});

it("says a missing job is missing, with a way back, and waits before saying so", () => {
  const page = render("/jobs/gone");
  expect(page).toContain(">Job not found</h1>");
  expect(page).toContain('href="/jobs?time=all"');
  expect(render("/threads/gone", {}, "")).toContain(">Opening the job…</h1>");
});
