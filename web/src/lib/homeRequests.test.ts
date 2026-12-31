import { expect, it } from "vitest";
import type { Bot, TaskApproval } from "../api";
import type { Job } from "../hearth/model";
import { homeRequests } from "./homeRequests";

const job = (id: string, task?: string) => ({ id, bot: "fern", task, state: "waiting" }) as Job;
const approval = (id: string) => ({ id, actor: "bot:pip" }) as TaskApproval;

it("puts first what the approvals list cannot show", () => {
  const inbox = { waiting: [job("listed", "t1"), job("plain"), job("try", "sample")], otherApprovals: [approval("t2")], prompts: [{ id: "bracken" } as Bot] };
  const all = homeRequests(inbox, [approval("t1"), approval("t2")], { bracken: "Which date?" }, true);
  expect(all.map(request => request.key)).toEqual(["prompt:bracken", "job:plain", "job:try", "job:listed", "task:t2"]);
  expect(all[0].question).toBe("Which date?");
  expect(all[3].approval?.id).toBe("t1");
  expect(all[4].bot).toBe("pip");
});
