import { expect, it } from "vitest";
import type { InboxItem, TaskApproval } from "../api";
import { formatElapsed, jobElapsed, jobProgress, jobStepResult, liveJobsForRoom, liveJobStatus, liveStepLabels, truncatedJobResult, type LiveJobStep } from "./liveJobs";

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

const step = (status: LiveJobStep["status"], created: string, completed?: string): LiveJobStep =>
  ({ item: work(`${status}-${created}`, { created_at: created, completed_at: completed }), status });

it("counts a job's steps for its progress bar, with the paused ones apart", () => {
  const running = [step("done", "2026-12-09T08:00:00Z", "2026-12-09T08:00:30Z"), step("waiting", "2026-12-09T08:00:31Z"), step("queued", "2026-12-09T08:00:32Z")];
  expect(jobProgress(running)).toEqual({ total: 3, done: 1, needs: 1, over: false, label: "Step 2 of 3" });
  const finished = [step("done", "2026-12-09T08:00:00Z", "2026-12-09T08:00:20Z"), step("done", "2026-12-09T08:00:05Z", "2026-12-09T08:00:41Z")];
  expect(jobProgress(finished)).toEqual({ total: 2, done: 2, needs: 0, over: true, label: "2 of 2 steps" });
  expect(jobProgress([step("done", "2026-12-09T08:00:00Z"), step("failed", "2026-12-09T08:00:01Z")]).label).toBe("1 of 2 steps");
  expect(liveStepLabels.waiting).toBe("Needs you");
});

it("times a job to now while it runs and to its last completion once it ends", () => {
  const now = Date.parse("2026-12-09T08:01:12Z");
  expect(jobElapsed([step("done", "2026-12-09T08:00:00Z", "2026-12-09T08:00:30Z"), step("working", "2026-12-09T08:00:31Z")], now)).toBe(72_000);
  expect(jobElapsed([step("done", "2026-12-09T08:00:00Z", "2026-12-09T08:00:20Z"), step("done", "2026-12-09T08:00:05Z", "2026-12-09T08:00:41Z")], now)).toBe(41_000);
  expect(jobElapsed([step("done", "2026-12-09T08:00:00Z")], now)).toBeUndefined();
  expect(jobElapsed([step("queued", "")], now)).toBeUndefined();
  expect([41_000, 59_999, 72_000, 3_723_000].map(formatElapsed)).toEqual(["41s", "59s", "1m 12s", "1h 2m"]);
});

it("keeps a deleted hob's step, but not one belonging to another workshop", () => {
  const rows = ["fern", "gone", "elsewhere"].map(recipient => work(recipient, { recipient, origin_turn_id: "turn" }));
  const found = (known?: Set<string>) => liveJobsForRoom("bracken", ["bracken", "fern"], [], rows, [], known).jobs[0].steps.map(s => s.item.recipient).sort();
  expect(found(new Set(["bracken", "fern", "elsewhere"]))).toEqual(["fern", "gone"]);
  expect(found()).toEqual(["fern"]);
});
