import { describe, expect, it } from "vitest";
import type { Bot, TaskApproval } from "../api";
import type { JobThread } from "../lib/jobThreads";
import type { Job } from "../lib/model";
import { hobRequests, jobChips, phoneDecisions } from "./phone";

const job = (id: string, bot: string, state = "waiting") => ({ id, bot, state, task: `task-${id}`, title: id }) as Job;
const task = (id: string, bot: string) => ({ id, actor: `bot:${bot}`, state: "TASK_APPROVAL_STATE_WAITING" }) as TaskApproval;
const thread = (id: string, tone: JobThread["tone"], at: number, open = tone !== "done") =>
  ({ id, kind: "job", number: at, title: id, bot: "fern", tone, state: tone, needs: tone === "attention" ? 1 : 0, at, open }) as JobThread;

describe("phoneDecisions", () => {
  it("shows waiting jobs first, with their thread, then other requests, then questions", () => {
    const threads = [thread("scan", "attention", 142)];
    const { first, more } = phoneDecisions({
      waiting: [job("scan", "fern")], otherApprovals: [task("open", "pip")], prompts: [{ id: "bracken" } as Bot],
    }, threads);
    expect(first).toMatchObject({ kind: "job", bot: "fern", thread: { id: "scan" } });
    expect(more).toBe(2);
  });

  it("names the hob of a request that pauses no job", () => {
    const { first, more } = phoneDecisions({ waiting: [], otherApprovals: [task("open", "pip")], prompts: [] }, []);
    expect(first).toMatchObject({ kind: "task", bot: "pip" });
    expect(more).toBe(0);
  });

  it("is empty when nothing waits", () => {
    expect(phoneDecisions({ waiting: [], otherApprovals: [], prompts: [] }, []).first).toBeUndefined();
  });
});

describe("hobRequests", () => {
  it("counts a hob's waiting jobs, its other requests and its question", () => {
    const inbox = { waiting: [job("a", "fern"), job("b", "pip")], otherApprovals: [task("c", "fern")] };
    expect(hobRequests(inbox, { fern: { ask: {} } }, "fern")).toBe(3);
    expect(hobRequests(inbox, {}, "pip")).toBe(1);
    expect(hobRequests(inbox, {}, "bracken")).toBe(0);
  });
});

describe("jobChips", () => {
  it("lists open threads only, waiting on you first, then newest", () => {
    const chips = jobChips([thread("old", "working", 1), thread("done", "done", 3), thread("new", "working", 2), thread("asks", "attention", 0)]);
    expect(chips.map(c => c.id)).toEqual(["asks", "new", "old"]);
  });
});
