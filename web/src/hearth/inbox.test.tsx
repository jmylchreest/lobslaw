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

function inbox(state: string) {
  const snapshot = { artifacts: [], deliveries: [], schedules: [], monitors: [], last: "", prefs: { timezone: "UTC" },
    jobs: [{ id: "scan", bot: "fern", team: "ours", state, task: "task-1", title: "Pricing scan", created: "2026-12-06T12:00:00Z" }] } as unknown as Snapshot;
  harness.index = 0;
  harness.values = [false, [], [], snapshot, [{ id: "fern", display_name: "Fern", enabled: true, group_id: "ours" }],
    [{ id: "ours", name: "Hollow Lane workshop", is_default: true }], "user:james", "", "", ""];
  const html = renderToStaticMarkup(<MemoryRouter initialEntries={["/inbox?filter=needs"]}><Hearth/></MemoryRouter>);
  return html.match(/<article class="hb-mail needs">(.*?)<\/article>/s)![1];
}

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
