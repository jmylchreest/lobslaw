import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import { Schedules } from "./forms";
import type { RoutineHistory } from "./model";

const fixture = vi.hoisted(() => ({ histories: [] as RoutineHistory[] }));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useState: (initial: unknown) => [Array.isArray(initial) ? fixture.histories : initial, vi.fn()],
}));
vi.mock("../frame/DeskProvider", () => ({
  useDesk: () => ({
    state: { prefs: { timezone: "UTC" }, schedules: [], monitors: [], jobs: [], last: "2026-12-26T09:00:00Z" },
    bots: [], team: null, mutate: vi.fn(), setMessage: vi.fn(),
  }),
}));
vi.mock("../ui/button", () => ({ Button: () => null }));
vi.mock("../lib/chime", () => ({ chime: vi.fn() }));
vi.mock("./Hearth", () => ({ Portrait: () => null }));

it("lists owner-authorised bot routines and their history on Schedules", () => {
  fixture.histories = [{ id: "routine", source: "bot", owner: "user:alice", bot: "worker", title: "Morning brief", timezone: "Europe/London", schedule: "0 9 * * *", nextRun: "2026-12-27T09:00:00Z", paused: false,
    history: [
      { at: "2026-12-26T09:00:00Z", outcome: "queued", task: "task", inbox: "item", approval: "pending", execution: "waiting", delivery: "unknown" },
      { at: "2026-12-25T09:00:00Z", outcome: "skipped: previous occurrence is still active", delivery: "unknown" },
      { at: "2026-12-24T09:00:00Z", outcome: "dispatch failed", delivery: "unknown" },
    ],
  }];
  const html = renderToStaticMarkup(<MemoryRouter><Schedules/></MemoryRouter>);
  expect(html).toContain("Bot routines");
  expect(html).toContain("Morning brief");
  expect(html).toContain("user:alice");
  expect(html).toContain("Europe/London");
  expect(html).toContain("Next run ·");
  expect(html).not.toContain("No upcoming runs");
  expect(html).toContain("Run history");
  expect(html).toContain("Approval: pending");
  expect(html).toContain('href="/approvals/task"');
  expect(html).toContain("Execution: waiting");
  expect(html).toContain("Delivery: unknown");
  expect(html).toContain("Inbox item item");
  expect(html.indexOf("queued")).toBeLessThan(html.indexOf("skipped"));
  expect(html).toContain("dispatch failed");
});
