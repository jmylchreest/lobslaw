import { expect, it } from "vitest";
import type { Bot, InboxItem, TaskApproval } from "../api";
import { boardColumns } from "./boardCards";
import { jobThreads } from "./jobThreads";
import type { LiveJob, LiveJobStatus } from "./liveJobs";
import type { Job, RoutineHistory, Snapshot } from "./model";
import { jobList, jobRow, runList } from "./jobRows";

const now = Date.parse("2026-12-30T12:00:00Z");
const ago = (minutes: number) => new Date(now - minutes * 60_000).toISOString();
const bots = [{ id: "fern", display_name: "Fern" }, { id: "pip", display_name: "Pip" }] as Bot[];
const job = (extra: Partial<Job>): Job => ({ id: "j", title: "Scan", outcome: "", context: "", bot: "fern", team: "hollow", formats: [], created: ago(10), state: "working", number: 4, ...extra });
const task = (id: string, state: TaskApproval["state"] = "TASK_APPROVAL_STATE_WAITING", actor = "bot:fern") => ({ id, actor, state, revision: "1" }) as TaskApproval;
const step = (id: string, recipient: string, status: LiveJobStatus, approval?: TaskApproval) =>
  ({ item: { id, recipient, subject: `${id} step`, task_id: approval?.id, created_at: ago(20) } as InboxItem, approval, status });
const shared = (...steps: LiveJob["steps"]): LiveJob => ({ id: "turn", at: now - 3_600_000, steps });
const facts = { name: "Fern", bots, approvals: [] as TaskApproval[], now, zone: "UTC" };

const card = (threads: ReturnType<typeof jobThreads>, progress?: Snapshot["progress"]) =>
  Object.values(boardColumns(threads, { time: "all", hob: "", progress, now, zone: "UTC" })).flat()[0];
function row(extra: Partial<Job>, state: Partial<Snapshot> = {}, progress?: Snapshot["progress"]) {
  const threads = jobThreads({ jobs: [job(extra)], live: [], deliveries: state.deliveries ?? [] });
  return jobRow(card(threads, progress), { ...facts, state: state as Snapshot });
}
const sharedRow = (...steps: LiveJob["steps"]) =>
  jobRow(card(jobThreads({ jobs: [], live: [shared(...steps)], lead: "bracken", deliveries: [] })), { ...facts, state: {} as Snapshot });
const detail = (value: { detail: string | string[] }) => [value.detail].flat().join(" · ");

it("says what a waiting job asks, without passing its age off as the wait", () => {
  const waiting = row({ state: "waiting", task: "t" });
  expect(waiting).toMatchObject({ tone: "attention", end: "", to: "/threads/j" });
  expect(detail(waiting)).toBe("HOB-4 · Fern needs your approval");
  expect(detail(row({ state: "uncertain" }))).toContain("may have run");
});

it("describes shared work by the step that waits, not the first with a task", () => {
  const done = step("first", "fern", "done", task("a", "TASK_APPROVAL_STATE_COMPLETED"));
  const stuck = step("second", "pip", "uncertain", task("b", "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN", "bot:pip"));
  const uncertain = sharedRow(done, stuck);
  expect(uncertain.bot).toBe("pip");
  expect(detail(uncertain)).toBe("Pip’s last step may have run");
  expect(detail(sharedRow(done, step("second", "pip", "uncertain")))).toContain("may have run");
  expect(detail(sharedRow(step("first", "fern", "waiting", task("a")), stuck))).toContain("may have run");
});

it("shows a running job's latest step and percent, else its age", () => {
  const reported = row({}, {}, [{ job: "j", bot: "fern", team: "hollow", step: "Reading", percent: 40, updated: ago(1) }]);
  expect(reported).toMatchObject({ tone: "running", end: "40%" });
  expect(detail(reported)).toBe("HOB-4 · Reading · 1m ago");
  expect(row({}).end).toBe("10m ago");
});

it("names what a finished job handed over as Files does", () => {
  const delivery = { id: "d", title: "Scan", kind: "result", text: "", bot: "fern", team: "hollow", date: ago(1), read: false, archived: false };
  const artifact = (files: string[]) => ({ id: "a", title: "Scan", bot: "fern", team: "hollow", versions: [{ number: 1, text: "", date: ago(1), job: "j", files: files.map(format => ({ name: format, format, size: 1 })) }] });
  const done = (files?: string[]) => detail(row({ state: "delivered", delivery: "d", ended: ago(1) },
    { deliveries: [files ? { ...delivery, artifact: "a", version: 1 } : delivery], artifacts: files && [artifact(files)] }));
  expect(done()).toBe("HOB-4 · Done · Note");
  expect(done([])).toBe("HOB-4 · Done · Note");
  expect(done(["pdf", "csv"])).toBe("HOB-4 · Done · Report, PDF and CSV");
});

it("says how an unfinished job ended, and names one with no title", () => {
  const failed = row({ state: "failed", title: "  ", error: "The hob is no longer in the workshop.", ended: ago(1) });
  expect(failed).toMatchObject({ tone: "failed", end: "Failed", title: "Untitled job" });
  expect(detail(failed)).toBe("HOB-4 · The hob is no longer in the workshop. · 11:59");
  expect(row({ state: "denied" }).end).toBe("Denied");
  expect(detail(row({ state: "queued" }))).toBe("HOB-4 · Queued");
});

function list(jobs: Job[], extra: Partial<Parameters<typeof jobList>[0]> = {}) {
  return jobList({ threads: jobThreads({ jobs, live: [], deliveries: [] }), requests: [], bots, state: {} as Snapshot, approvals: [], time: "week", hob: "", now, zone: "UTC", ...extra });
}

it("lists a question and a request with no job among what waits", () => {
  const { waiting } = list([], { requests: [{ key: "prompt:pip", bot: "pip", question: "Which date?" }, { key: "task:x", bot: "fern", approval: task("x") }] });
  expect(waiting.map(w => [w.title, w.to])).toEqual([["Pip has a question", "/bots/pip"], ["Fern needs your approval", "/approvals/x"]]);
});

it("lists a job once when Home asks about it, and as running once it has moved on", () => {
  const asked = job({ state: "waiting", task: "t" });
  const once = list([asked], { requests: [{ key: "job:j", bot: "fern", job: asked }] });
  expect([once.waiting.length, once.running.length]).toEqual([1, 0]);
  const lagging = list([job({ task: "t" })], { requests: [{ key: "task:t", bot: "fern", approval: task("t") }] });
  expect([lagging.waiting.map(w => w.key), lagging.running.length]).toEqual([["j"], 0]);
  const decided = list([asked]);
  expect([decided.waiting.length, decided.running.map(r => detail(r))]).toEqual([0, ["HOB-4 · Working"]]);
});

it("counts what the hob and time filters leave out", () => {
  const jobs = [job({ id: "a", state: "uncertain" }), job({ id: "b" }), job({ id: "old", state: "delivered", ended: ago(60 * 24 * 30), created: ago(60 * 24 * 30) })];
  const requests = [{ key: "job:a", bot: "fern", job: jobs[0] }];
  expect(list(jobs, { requests, hob: "pip" }).hidden).toEqual({ waiting: 1, running: 1, older: 0 });
  expect(list(jobs, { requests }).hidden).toEqual({ waiting: 0, running: 0, older: 1 });
  expect(list(jobs, { requests, time: "all" }).hidden.older).toBe(0);
});

it("puts bot routines among the next runs", () => {
  const routine = (id: string, extra: Partial<RoutineHistory> = {}): RoutineHistory =>
    ({ id, source: "bot", owner: "me", bot: "pip", team: "hollow", title: id, timezone: "UTC", schedule: "", nextRun: "2027-01-01T08:00:00Z", paused: false, history: [], ...extra });
  const runs = runList({ state: {} as Snapshot, routines: [routine("digest"), routine("off", { paused: true }), routine("theirs", { team: "other" }), routine("hearth", { source: "hearth" })], team: "hollow", bots, hob: "", now, zone: "UTC" });
  expect(runs.rows.map(r => [r.title, r.detail, r.end])).toEqual([["digest", ["Bot routine"], "Fri 08:00"]]);
});

it("lists a one-off reminder as coming up, then done or failed, with owner and time filters", () => {
  const reminder: RoutineHistory = { id: "stretch", source: "commitment", owner: "user:alice", bot: "fern", team: "hollow", title: "Time to stretch", timezone: "unknown", schedule: "", nextRun: ago(-3), paused: false, history: [] };
  const pending = runList({ state: {} as Snapshot, routines: [reminder], team: "hollow", bots, hob: "", now, zone: "UTC" });
  expect(pending.rows).toMatchObject([{ title: "Time to stretch", detail: ["Once"], end: "12:03" }]);
  for (const outcome of ["done", "failed"]) {
    const ended = { ...reminder, nextRun: undefined, paused: true, history: [{ at: ago(1), outcome }] };
    expect(runList({ state: {} as Snapshot, routines: [ended], bots, hob: "", now, zone: "UTC" }).rows).toEqual([]);
    const rows = list([], { routines: [ended], team: "hollow" }).finished;
    expect(rows).toMatchObject([{ title: "Time to stretch", end: "11:59", to: "/bots/fern" }]);
    expect(detail(rows[0])).toContain(outcome === "done" ? "Done" : "Reminder failed");
    expect(list([], { routines: [ended], hob: "pip" }).finished).toEqual([]);
    expect(list([], { routines: [ended], team: "other" }).finished).toEqual([]);
    const old = { ...ended, history: [{ at: ago(60 * 24 * 30), outcome }] };
    expect(list([], { routines: [old] }).hidden.older).toBe(1);
    expect(list([], { routines: [old], time: "all" }).finished).toHaveLength(1);
  }
});
