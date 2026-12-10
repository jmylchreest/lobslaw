import { afterEach, describe, expect, it, vi } from "vitest";
import type { InboxItem, TaskApproval } from "../api";
import { loadCatchUp, mergeBriefing, summarizeCatchUp, type BriefingData } from "./catchUp";
import type { Artifact, Delivery, Job, Snapshot } from "./model";

const checkedAt = Date.parse("2026-12-03T12:00:00Z");
const recent = "2026-12-03T11:30:00Z";
const old = "2026-11-29T09:00:00Z";
const bots = [{ id: "bracken" }, { id: "fern" }, { id: "pip" }];
const job = (id: string, fields: Partial<Job> = {}): Job => ({ id, title: id, outcome: "", bot: "fern", team: "hollow", context: "", formats: [], created: old, state: "waiting", ...fields });
const task = (id: string, state: TaskApproval["state"], fields: Partial<TaskApproval> = {}): TaskApproval => ({ id, actor: "bot:fern", revision: "1", state, createdAt: old, ...fields });
const result = (id: string, fields: Partial<Delivery> = {}): Delivery => ({ id, title: id, bot: "pip", team: "hollow", date: recent, kind: "result", text: "", archived: false, read: false, ...fields });
const report = (id: string, fields: Partial<Artifact> = {}): Artifact => ({ id, title: id, bot: "pip", team: "hollow", versions: [{ number: 1, text: "", date: recent, job: "", files: [] }], ...fields });
const activity = (id: string, fields: Partial<InboxItem> = {}): InboxItem => ({ id, recipient: "pip", sender: "bot:bracken", kind: "task", status: "claimed", subject: id, priority: 0, attempts: 1, created_at: old, ...fields });
const snapshot = (fields: Partial<Snapshot> = {}): Snapshot => ({ jobs: [], artifacts: [], deliveries: [], schedules: [], monitors: [], notes: {}, prefs: { timezone: "UTC", sound: false, quietStart: "", quietEnd: "", checksPaused: false }, last: recent, demo: false, now: recent, ...fields });
const data = (fields: Partial<BriefingData> = {}): BriefingData => ({ workspace: snapshot(), approvals: [], activity: [], issues: {}, checkedAt, ...fields });

afterEach(() => vi.unstubAllGlobals());

describe("workshop catch-up", () => {
  it("keeps old pending decisions and active work, scoped to this workshop", () => {
    const brief = summarizeCatchUp(data({
      workspace: snapshot({
        jobs: [job("needs a decision", { task: "approval" }), job("other workshop", { team: "other" }), job("underway", { state: "working" })],
        deliveries: [result("recent"), result("too old", { date: old }), result("other team", { team: "other" }), result("other bot", { bot: "willow" })],
      }),
      approvals: [task("approval", "TASK_APPROVAL_STATE_WAITING"), task("unknown", "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN"), task("outside", "TASK_APPROVAL_STATE_WAITING", { actor: "bot:willow" })],
      activity: [activity("queued", { status: "pending" }), activity("outside", { recipient: "willow" })],
    }), bots, "hollow", [{ id: "prompt1", bot: "bracken", reason: "Allow this once?" }]);
    expect(brief.needs).toEqual([
      expect.objectContaining({ title: "Allow this once?", to: "/bots/bracken" }),
      expect.objectContaining({ title: "needs a decision", to: "/approvals/approval" }),
      expect.objectContaining({ status: "Outcome uncertain", to: "/approvals/unknown" }),
    ]);
    expect(brief.finished.map(item => item.title)).toEqual(["recent"]);
    expect(brief.underway.map(item => item.to)).toEqual(["/jobs/underway", "/bots/pip?work=queued"]);
  });

  it("shows the versioned result once when job, inbox item, artifact, and approval overlap", () => {
    const brief = summarizeCatchUp(data({
      workspace: snapshot({
        jobs: [job("support", { task: "approval", delivery: "note" })], // waiting snapshot before it caught up
        artifacts: [report("support-report", { versions: [{ number: 2, text: "", date: recent, job: "support", files: [] }] })],
        deliveries: [result("note", { title: "Support report", job: "support", artifact: "support-report", version: 2, archived: true })],
      }),
      approvals: [task("approval", "TASK_APPROVAL_STATE_COMPLETED")],
      activity: [activity("work", { task_id: "approval", status: "done", result: "Finished", completed_at: recent }), activity("routine", { sender: "schedule:one:never", status: "done", result: "Silent run", completed_at: recent })],
    }), bots, "hollow");
    expect(brief.needs).toEqual([]);
    expect(brief.underway).toEqual([]);
    expect(brief.finished).toEqual([expect.objectContaining({ title: "Support report", to: "/artifacts/support-report?version=2" })]);
  });

  it("keeps a job visible when an approved task queues for the worker", () => {
    const brief = summarizeCatchUp(data({
      workspace: snapshot({ jobs: [job("review", { task: "approval" })] }),
      approvals: [task("approval", "TASK_APPROVAL_STATE_READY")],
    }), bots, "hollow");
    expect(brief.needs).toEqual([]);
    expect(brief.underway).toEqual([expect.objectContaining({ title: "review", status: "Queued", to: "/approvals/approval" })]);
  });
});

describe("loading the briefing", () => {
  it("finds an older approval across pages and reports other sources independently", async () => {
    const fetch = vi.fn(async (path: string) => {
      if (path === "/v1/hearth") return Response.json(snapshot());
      if (path === "/v1/task-approvals?after=") return Response.json({ nextAfterId: "older" });
      if (path === "/v1/task-approvals?after=older") return Response.json({ records: [task("old pending", "TASK_APPROVAL_STATE_WAITING")] });
      return new Response("unavailable", { status: 503 });
    });
    vi.stubGlobal("fetch", fetch);
    const fetched = await loadCatchUp(new AbortController().signal);
    expect(fetched.issues).toEqual({ activity: "unavailable" });
    expect(summarizeCatchUp(fetched, bots, "hollow").needs.map(row => row.id)).toEqual(["task:old pending"]);
  });

  it("labels an interrupted approval scan partial and keeps the records it loaded", async () => {
    vi.stubGlobal("fetch", vi.fn(async (path: string) => {
      if (path === "/v1/hearth") return Response.json(snapshot());
      if (path.startsWith("/v1/activity")) return Response.json({ items: [] });
      if (path === "/v1/task-approvals?after=") return Response.json({ records: [task("first", "TASK_APPROVAL_STATE_WAITING")], nextAfterId: "older" });
      return new Response("unavailable", { status: 503 });
    }));
    const fetched = await loadCatchUp(new AbortController().signal);
    expect(fetched.issues).toEqual({ approvals: "partial" });
    expect(fetched.approvals.map(row => row.id)).toEqual(["first"]);
  });
});

it("keeps each record's newest revision when a full catch-up meets the polled workshop", () => {
  const live = data({ approvals: [task("shared", "TASK_APPROVAL_STATE_COMPLETED", { revision: "3" })], activity: [activity("work", { revision: 2, status: "done" })] });
  const fetched = data({
    approvals: [task("shared", "TASK_APPROVAL_STATE_WAITING", { revision: "2" }), task("older-page", "TASK_APPROVAL_STATE_WAITING")],
    activity: [activity("work", { revision: 1 }), activity("work", { recipient: "fern", revision: 1 })],
    issues: { activity: "partial" },
  });
  const merged = mergeBriefing(live, fetched);
  expect(merged.approvals.map(row => [row.id, row.state])).toEqual([["shared", "TASK_APPROVAL_STATE_COMPLETED"], ["older-page", "TASK_APPROVAL_STATE_WAITING"]]);
  expect(merged.activity.map(item => [item.recipient, item.status])).toEqual([["pip", "done"], ["fern", "claimed"]]);
  expect(merged.issues).toEqual({ activity: "partial" });
  expect(merged.workspace).toBe(live.workspace);
  expect(mergeBriefing(live)).toBe(live);
});
