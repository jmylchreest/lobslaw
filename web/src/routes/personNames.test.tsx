import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import type { Group, TaskApproval } from "../api";
import { Company } from "./Company";
import { LearnedReviews } from "./LearnedReviews";
import { TaskApprovals } from "./TaskApprovals";

const fixture = vi.hoisted(() => ({ bots: [] as unknown[], records: [] as unknown[], ideas: [] as unknown[] }));
vi.mock("../api", async original => {
  const real = await original<typeof import("../api")>();
  return { ...real, api: { ...real.api,
    session: () => ({ user_id: "user:8805536611", display_name: "Stephen" }),
    listBots: () => fixture.bots, activity: () => [],
    taskApprovals: () => ({ records: fixture.records }), learnedReviews: () => fixture.ideas,
  } };
});
vi.mock("../components/ui", async original => ({
  ...await original<typeof import("../components/ui")>(),
  useLoad: (load: () => unknown) => ({ data: load(), loading: false, reload: vi.fn() }),
}));
const session = { user_id: "user:8805536611", display_name: "Stephen" };

it("names actors and restart owners through the older approvals entry point", () => {
  fixture.bots = [];
  fixture.records = [{
    id: "task", actor: session.user_id, revision: "1", state: "TASK_APPROVAL_STATE_COMPLETED",
    restarts: [{ owner: session.user_id, restartedAt: "2026-12-31T12:00:00Z" }],
  } satisfies TaskApproval];
  const html = renderToStaticMarkup(<MemoryRouter><TaskApprovals /></MemoryRouter>);
  expect(html).toContain("Stephen");
  expect(html).toContain("Restart requested by Stephen");
  expect(html).not.toMatch(/user:|8805536611/);
});

it("names proposal authors through the older learned entry point", () => {
  fixture.bots = [{ id: "chief", display_name: "Bracken" }];
  fixture.ideas = [
    { id: "own", name: "Own idea", author: session.user_id },
    { id: "hob", name: "Hob idea", author: "bot:chief" },
  ];
  const html = renderToStaticMarkup(<MemoryRouter><LearnedReviews /></MemoryRouter>);
  expect(html).toContain("by Stephen");
  expect(html).toContain("by Bracken");
  expect(html).not.toMatch(/user:|bot:chief|8805536611/);
});

it("tidies an unknown workshop owner's id in the older company entry point", () => {
  fixture.bots = [];
  const group = { id: "other", name: "Other workshop", owner: "user:amira", mine: false } as Group;
  const html = renderToStaticMarkup(<MemoryRouter><Company group={group} onRenamed={() => {}} /></MemoryRouter>);
  expect(html).toContain('title="Owned by Amira"');
  expect(html).not.toMatch(/user:|8805536611/);
});

it("names a workshop owner from the reader's session", () => {
  fixture.bots = [];
  const group = { id: "own", name: "Our workshop", owner: session.user_id, mine: false } as Group;
  const html = renderToStaticMarkup(<MemoryRouter><Company group={group} onRenamed={() => {}} /></MemoryRouter>);
  expect(html).toContain('title="Owned by Stephen"');
});

it("names hob restart owners from the existing approvals roster", () => {
  fixture.bots = [{ id: "chief", display_name: "Bracken" }];
  fixture.records = [{
    id: "task", actor: "bot:chief", revision: "1", state: "TASK_APPROVAL_STATE_COMPLETED",
    restarts: [{ owner: "bot:chief", restartedAt: "2026-12-31T12:00:00Z" }],
  } satisfies TaskApproval];
  const html = renderToStaticMarkup(<MemoryRouter><TaskApprovals /></MemoryRouter>);
  expect(html).toContain("Restart requested by Bracken");
});
