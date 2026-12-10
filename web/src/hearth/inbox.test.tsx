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

beforeEach(() => vi.stubGlobal("localStorage", { getItem: () => null }));
afterEach(() => vi.unstubAllGlobals());

function render(route: string, state: string, extra: Partial<Snapshot> = {}, task = "task-1", approvals: unknown[] = []) {
  const snapshot = { artifacts: [], deliveries: [], schedules: [], monitors: [], last: "", prefs: { timezone: "UTC" }, demo: !!extra.demo,
    jobs: [{ id: "scan", bot: "fern", team: "ours", state, task, title: "Pricing scan", created: "2026-12-06T12:00:00Z" }] } as unknown as Snapshot;
  snapshot.jobs = [...snapshot.jobs!, ...extra.jobs ?? []];
  snapshot.deliveries = extra.deliveries ?? [];
  harness.index = 0;
  harness.values = [false, approvals, [], snapshot, [{ id: "fern", display_name: "Fern", enabled: true, group_id: "ours" }],
    [{ id: "ours", name: "Hollow Lane workshop", is_default: true }], "user:james", "", "", ""];
  return renderToStaticMarkup(<MemoryRouter initialEntries={[route]}><Hearth/></MemoryRouter>);
}

const inbox = (state: string, extra?: Partial<Snapshot>, task?: string) => render("/inbox?filter=needs", state, extra, task).match(/<article class="hb-mail needs">(.*?)<\/article>/s)![1];
const roster = (state: string, extra?: Partial<Snapshot>, task?: string) => render("/hobs", state, extra, task).match(/<article class="hb-hob-row[^"]*">(.*?)<\/article>/s)![0];

const review = /<button type="button" class="hb-btn primary" aria-haspopup="dialog" aria-describedby="[^"]+">Review<\/button>/;

it("offers a real task's request for review in the drawer, never in one click", () => {
  const card = inbox("waiting");
  expect(card).toContain("<h3 id=\"needs-scan\">Fern needs your approval</h3><p>Pricing scan is paused until you decide.</p>");
  expect(card).toMatch(review);
  expect(card).not.toContain("Approve once");
  expect(card).not.toContain(">Deny<");
});

it("answers the sample workshop's request in one click, worded as everywhere else", () => {
  const card = inbox("waiting", { demo: true }, "sample");
  expect(card).toContain("Fern wants to open Sample notebook");
  expect(card).toContain("Read-only, for Pricing scan only. The job is paused.");
  expect(card).toMatch(/<button type="button" class="hb-btn primary" aria-describedby="needs-scan">Approve once<\/button><button type="button" class="hb-btn" aria-describedby="needs-scan">Deny<\/button>/);
  expect(card).not.toContain("aria-haspopup");
  // The same request, the same words and the same actions, on the Team roster.
  const row = roster("waiting", { demo: true }, "sample");
  expect(row).toContain("Fern wants to open Sample notebook");
  expect(row).toContain(">Approve once</button>");
});

it("shows a task approval with no job behind it on the hob's Team card, for review", () => {
  const approval = { id: "task-9", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: "2026-12-06T12:00:00Z",
    operation: { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page" } };
  const row = render("/hobs", "done", {}, "", [approval]).match(/<article class="hb-hob-row[^"]*">(.*?)<\/article>/s)![0];
  expect(row).toContain('<article class="hb-hob-row needs">');
  expect(row).toContain('<strong id="request-fern">Fern needs your approval</strong><p>Open the pricing page. The task is paused until you decide.</p>');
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
  expect(row).toContain("Check whether pricing scan finished.");
  expect(row).toMatch(/href="\/jobs\/scan"[^>]*>Review what happened/);
  expect(row).not.toContain("Ready for another job");
  expect(row).not.toContain("Answer");
  const waiting = roster("waiting");
  expect(waiting).toContain("Fern needs your approval");
  expect(waiting).toMatch(review);
  expect(waiting).not.toContain("Approve once");
});

it("keeps links to current work and results beside an uncertain job's review", () => {
  const working = roster("uncertain", { jobs: [{ id: "draft", bot: "fern", team: "ours", state: "working", title: "Draft report", created: "2026-12-06T12:30:00Z" }] } as unknown as Partial<Snapshot>);
  expect(working).toMatch(/href="\/jobs\/draft"[^>]*>Draft report/);
  expect(working).toMatch(/href="\/jobs\/draft"[^>]*>View work/);
  expect(working).toMatch(/href="\/jobs\/scan"[^>]*>Review what happened/);
  const result = roster("uncertain", { deliveries: [{ id: "brief", bot: "fern", team: "ours", kind: "result", title: "Workshop brief", date: "2026-12-06T12:30:00Z" }] } as unknown as Partial<Snapshot>);
  expect(result).toMatch(/href="\/inbox\/brief"[^>]*>Read/);
  expect(result).toMatch(/href="\/jobs\/scan"[^>]*>Review what happened/);
});

it("links a moved hob's roster row to its result in this workshop", () => {
  const delivery = (id: string, team: string, date: string) => ({ id, bot: "fern", team, kind: "result", title: id, date });
  const row = roster("uncertain", { deliveries: [delivery("old-workshop", "theirs", "2026-12-06T13:00:00Z"), delivery("this-workshop", "ours", "2026-12-06T12:30:00Z")] } as unknown as Partial<Snapshot>);
  expect(row).toMatch(/href="\/inbox\/this-workshop"[^>]*>Read/);
  expect(row).not.toContain("old-workshop");
});
