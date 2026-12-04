import { expect, it } from "vitest";
import type { TaskApproval } from "../api";
import type { Job, Snapshot } from "./model";
import { inboxDecisions, recentInbox } from "./DailyBrief";

it("lists workshop decisions and does not repeat a job's task approval", () => {
  const approval = (id: string): TaskApproval => ({ id, actor: "bot:bracken", revision: "1", state: "TASK_APPROVAL_STATE_WAITING" });
  const jobs = [
    { id: "job", team: "ours", state: "waiting", title: "Review report", task: "linked" },
    { id: "other", team: "elsewhere", state: "waiting", title: "Other workshop" },
  ] as Job[];
  const { waiting } = recentInbox({ jobs } as Snapshot, "ours", Date.now());
  expect(inboxDecisions(waiting, [approval("linked"), approval("unlinked")], [{ bot: "fern", reason: "May I continue?" }]).map(row => row.to))
    .toEqual(["/jobs/job", "/approvals/unlinked", "/bots/fern"]);
});
