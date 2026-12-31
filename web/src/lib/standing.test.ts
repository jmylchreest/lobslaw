import { expect, it } from "vitest";
import type { InboxItem, TaskApproval } from "../api";
import type { Job, Snapshot } from "../hearth/model";
import { inboxSummary } from "../hearth/presentation";
import { ACTIVITY_LIMIT, standing, unreadUntil, type StandingFacts } from "./standing";

const job = (id: string, fields: Partial<Job> = {}): Job => ({ id, title: id, outcome: "", bot: "fern", team: "ours", context: "", formats: [], created: "2026-12-09T11:50:00Z", state: "waiting", ...fields });
const task = (id: string, state: TaskApproval["state"]): TaskApproval => ({ id, actor: "bot:fern", revision: "1", state });
const state = (jobs: Job[] = []) => ({ jobs, deliveries: [], demo: false, prefs: {}, now: "2026-12-09T12:00:00Z" }) as unknown as Snapshot;
const bots = [{ id: "fern", enabled: true, group_id: "ours" }] as StandingFacts["bots"];
const read = { workspace: true, hobs: true, approvals: true, activity: true };
const of = (facts: Partial<StandingFacts> = {}) => standing({ state: state(), team: "ours", bots, approvals: [], activity: [], sessions: {}, read, ...facts });

it("lists a task that may or may not have run", () => {
  const approvals = [task("lost", "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN")];
  expect(of({ approvals }).requests.map(r => r.key)).toEqual(["task:lost"]);
  expect(inboxSummary(state(), "ours", bots, approvals, {}).needsYou).toBe(1);
});

it("counts a decided task's job as running, not as waiting on the reader", () => {
  for (const decided of ["TASK_APPROVAL_STATE_READY", "TASK_APPROVAL_STATE_RUNNING", "TASK_APPROVAL_STATE_RESUMING"] as const) {
    const result = of({ state: state([job("scan", { task: "a" })]), approvals: [task("a", decided)] });
    expect(result.requests).toEqual([]);
    expect(result.running.map(j => j.id)).toEqual(["scan"]);
  }
  const over = of({ state: state([job("scan", { task: "a" })]), approvals: [task("a", "TASK_APPROVAL_STATE_DENIED")] });
  expect([over.requests, over.running]).toEqual([[], []]);
});

it("does not also call a job running while its task waits", () => {
  const result = of({ state: state([job("scan", { task: "a", state: "working" })]), approvals: [task("a", "TASK_APPROVAL_STATE_WAITING")] });
  expect(result.requests.map(r => r.key)).toEqual(["task:a"]);
  expect(result.running).toEqual([]);
});

it("says what is known, and names what failed", () => {
  expect(of()).toMatchObject({ needsKnown: true, runningKnown: true, checking: false, notes: [] });
  expect(of({ read: { ...read, approvals: false } })).toMatchObject({ needsKnown: false, runningKnown: true, notes: ["Some records did not load: task approvals."] });
  expect(of({ read: { ...read, activity: false } })).toMatchObject({ needsKnown: true, runningKnown: false });
  expect(of({ read: { ...read, hobs: undefined } })).toMatchObject({ needsKnown: false, checking: true, notes: [] });
  expect(of({ read: { ...read, activity: "part" } })).toMatchObject({ runningKnown: false, notes: ["Only the latest hob activity was checked."] });
});

it("says when nothing is running the schedules", () => {
  const at = (last: string) => of({ state: { ...state(), last } as Snapshot }).notes;
  expect(at("2026-12-09T11:58:00Z")).toEqual([]);
  expect(at("2026-12-09T11:50:00Z")).toEqual([expect.stringMatching(/^Schedules and watches may have stopped\. They were last checked .*:50.*\.$/)]);
  // In the workshop's own time, not the browser's.
  expect(of({ state: { ...state(), last: "2026-12-09T11:50:00Z", prefs: { timezone: "Asia/Kolkata" } } as Snapshot }).notes[0]).toMatch(/\b(5|17):20/);
  // A new workshop has not checked anything yet.
  expect(at("0001-01-01T00:00:00Z")).toEqual([]);
});

it("knows how late work missing from a full list could have ended", () => {
  const items = (count: number, created_at?: string) => Array.from({ length: count }, () => ({ created_at }) as InboxItem);
  expect(unreadUntil(items(ACTIVITY_LIMIT - 1, "2026-09-01T10:00:00Z"))).toBe(0);
  expect(unreadUntil([...items(ACTIVITY_LIMIT - 1, "2026-09-03T10:00:00Z"), ...items(1, "2026-09-01T10:00:00Z")])).toBe(Date.parse("2026-09-02T10:00:00Z"));
  expect(unreadUntil(items(ACTIVITY_LIMIT))).toBeGreaterThan(Date.now());
});
