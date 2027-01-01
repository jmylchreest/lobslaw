import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import type { TaskApproval } from "../../api";
import { Request } from "./Request";

const fixture = vi.hoisted(() => ({ record: {} as TaskApproval }));
vi.mock("../../frame/DeskProvider", () => ({ useDesk: () => ({
  state: { jobs: [] }, roster: [], taskRecords: [], user: "user:8805536611", userName: "Stephen",
}) }));
vi.mock("./useRequestRecord", () => ({ useRequestRecord: () => ({ record: fixture.record, reload: vi.fn(), accept: vi.fn() }) }));

it.each(["user:8805536611", "user:unknown"])("names request actor and restart owner %s", actor => {
  fixture.record = {
    id: "task", actor, revision: "1", state: "TASK_APPROVAL_STATE_COMPLETED",
    restarts: [{ owner: actor, restartedAt: "2026-12-31T12:00:00Z" }],
  };
  const name = actor === "user:8805536611" ? "Stephen" : "Unknown";
  const html = renderToStaticMarkup(<MemoryRouter><Request /></MemoryRouter>);
  expect(html).toContain(`${name}’s request`);
  expect(html).toContain(`Restart requested by ${name}`);
  expect(html).not.toMatch(/user:|8805536611/);
});
