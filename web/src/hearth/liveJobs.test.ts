import { expect, it } from "vitest";
import type { InboxItem, TaskApproval } from "../api";
import { jobStepResult, liveJobsForRoom, liveJobStatus, truncatedJobResult } from "./liveJobs";

const work = (id: string, fields: Partial<InboxItem> = {}): InboxItem => ({
  id, recipient: "fern", sender: "bot:bracken", kind: "task", status: "pending", subject: id, priority: 0, attempts: 0, origin_turn_id: "turn-1", ...fields,
});
const bots = ["bracken", "fern", "pip"];

it("groups a request’s steps and matching return receipts without consuming unrelated work", () => {
  const fern = work("fern-step");
  const pip = work("pip-step", { recipient: "pip" });
  const reply = work("reply", { recipient: "bracken", sender: "bot:fern", kind: "result", correlation_id: fern.id });
  const unrelated = work("unrelated", { recipient: "bracken", sender: "bot:pip", kind: "result", correlation_id: fern.id });
  const otherTurn = work("other-turn", { origin_turn_id: "turn-2" });
  const outsideTeam = work("outside", { recipient: "other-workshop" });
  const legacy = work("legacy", { origin_turn_id: undefined });
  const { jobs, covers } = liveJobsForRoom("bracken", bots, [reply, unrelated], [pip, fern, otherTurn, outsideTeam, legacy, reply], []);
  expect(jobs.map(job => job.id)).toEqual(["turn-1", "turn-2"]);
  expect(jobs[0].steps.map(step => step.item.id)).toEqual(["fern-step", "pip-step"]);
  expect(jobs[0].steps[0].reply).toBe(reply);
  expect(covers(reply)).toBe(true);
  expect(covers(unrelated)).toBe(false);
  expect(covers(legacy)).toBe(false);
  expect(covers(outsideTeam)).toBe(false);
  expect(liveJobsForRoom("fern", bots, [fern], [pip], []).jobs).toEqual([]);
});

it("shows an actual approval before progress, and trusts completion over stale approval data", () => {
  const fern = work("fern-step", { task_id: "approval", status: "waiting", revision: "2" });
  const pip = work("pip-step", { recipient: "pip", status: "claimed" });
  const approval: TaskApproval = { id: "approval", actor: "bot:fern", state: "TASK_APPROVAL_STATE_WAITING", revision: "1" };
  const { jobs: waiting } = liveJobsForRoom("bracken", bots, [], [fern, pip], [approval]);
  expect(liveJobStatus(waiting[0].steps)).toBe("waiting");
  const { jobs: tracked } = liveJobsForRoom("bracken", bots, [], [fern], []);
  expect(liveJobStatus(tracked[0].steps)).toBe("tracked");
  const { jobs: done } = liveJobsForRoom("bracken", bots, [fern], [
    { ...fern, revision: "3", status: "done" }, { ...pip, status: "done" },
  ], [approval]);
  expect(done[0].id).toBe(waiting[0].id);
  expect(liveJobStatus(done[0].steps)).toBe("done");
});

it("never prefers a shortened activity result to full task or inbox evidence", () => {
  const item = work("fern-step", { result: "shortened result", truncated_fields: ["result"] });
  const approval: TaskApproval = { id: "approval", actor: "bot:fern", state: "TASK_APPROVAL_STATE_COMPLETED", revision: "1", result: "full task result" };
  const step = { item, approval, status: "done" as const };
  expect(truncatedJobResult(step)).toBe(item);
  expect(jobStepResult(step)).toBe("full task result");
  expect(jobStepResult(step, work(item.id, { result: "full inbox result" }))).toBe("full inbox result");
  expect(jobStepResult({ ...step, approval: undefined })).toBeUndefined();
});
