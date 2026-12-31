import { expect, it } from "vitest";
import type { InboxItem, TaskApproval } from "../api";
import { handoffProgress } from "./agentExchanges";

const handoff: InboxItem = { id: "handoff", recipient: "fern", sender: "bot:bracken", subject: "Check the notes", kind: "task", status: "waiting", priority: 0, attempts: 1, task_id: "task" };
const task: TaskApproval = { id: "task", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_RUNNING" };

it("keeps the review action tied to an actual pending decision as the handoff progresses", () => {
  expect(handoffProgress(handoff, handoff, task)).toEqual({ label: "Working", received: false });
  expect(handoffProgress(handoff, handoff, { ...task, state: "TASK_APPROVAL_STATE_WAITING" })).toMatchObject({ action: "Review request" });
  expect(handoffProgress(handoff, handoff, { ...task, state: "TASK_APPROVAL_STATE_READY" })).toEqual({ label: "Queued", received: false });
  expect(handoffProgress(handoff, handoff, { ...task, state: "TASK_APPROVAL_STATE_COMPLETED", result: "Notes checked" })).toMatchObject({ received: true, result: "Notes checked" });
});

it("does not claim approval is needed without a matching task or after a reply arrives", () => {
  const waiting = { ...task, state: "TASK_APPROVAL_STATE_WAITING" } as const;
  expect(handoffProgress(handoff, handoff)).toMatchObject({ action: "View task" });
  expect(handoffProgress(handoff, handoff, { ...waiting, actor: "bot:pip" })).toMatchObject({ action: "View task" });
  expect(handoffProgress(handoff, { ...handoff, status: "done" }, waiting)).toEqual({ label: "No reply recorded", received: true });
});
