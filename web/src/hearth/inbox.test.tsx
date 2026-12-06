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

function render(route: string, state: string, extra: Partial<Snapshot> = {}) {
  const snapshot = { artifacts: [], deliveries: [], schedules: [], monitors: [], last: "", prefs: { timezone: "UTC" },
    jobs: [{ id: "scan", bot: "fern", team: "ours", state, task: "task-1", title: "Pricing scan", created: "2026-12-06T12:00:00Z" }] } as unknown as Snapshot;
  snapshot.jobs = [...snapshot.jobs!, ...extra.jobs ?? []];
  snapshot.deliveries = extra.deliveries ?? [];
  harness.index = 0;
  harness.values = [false, [], [], snapshot, [{ id: "fern", display_name: "Fern", enabled: true, group_id: "ours" }],
    [{ id: "ours", name: "Hollow Lane workshop", is_default: true }], "user:james", "", "", ""];
  return renderToStaticMarkup(<MemoryRouter initialEntries={[route]}><Hearth/></MemoryRouter>);
}

const inbox = (state: string) => render("/inbox?filter=needs", state).match(/<article class="hb-mail needs">(.*?)<\/article>/s)![1];
const roster = (state: string, extra?: Partial<Snapshot>) => render("/hobs", state, extra).match(/<article class="hb-hob-row[^"]*">(.*?)<\/article>/s)![0];

it("asks the person to answer a waiting job", () => {
  const card = inbox("waiting");
  expect(card).toContain("Pricing scan is paused until you answer.");
  expect(card).toMatch(/href="\/jobs\/scan"[^>]*>Answer Fern/);
});

it("sends an uncertain job to review what happened, not to an answer", () => {
  const card = inbox("uncertain");
  expect(card).toContain("It isn’t clear whether Pricing scan finished. Check what happened before running it again.");
  expect(card).toMatch(/href="\/jobs\/scan"[^>]*>Review what happened/);
  expect(card).not.toContain("Answer");
  expect(card).not.toContain("paused until you answer");
});

it("offers review, not an answer or a new job, for a hob whose job is uncertain", () => {
  const row = roster("uncertain");
  expect(row).toContain("Check whether pricing scan finished.");
  expect(row).toMatch(/href="\/jobs\/scan"[^>]*>Review what happened/);
  expect(row).not.toContain("Ready for another job");
  expect(row).not.toContain("Answer");
  expect(roster("waiting")).toMatch(/href="\/jobs\/scan"[^>]*>Answer Fern/);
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
