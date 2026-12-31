import { expect, it } from "vitest";
import { jobThreads } from "../hearth/jobThreads";
import type { Delivery, Job } from "../hearth/model";
import { jobIntro, jobSource, recordRows, threadEntries } from "./jobView";

const job = (fields: Partial<Job> = {}): Job => ({ id: "scan", number: 2, title: "Scan", outcome: "Compare them [sample approval]", bot: "fern", team: "hollow", context: "", formats: [], created: "2026-12-30T09:00:00Z", state: "working", ...fields });
const thread = (fields: Partial<Job> = {}) => jobThreads({ jobs: [job(fields)], live: [], deliveries: [] })[0];
const step = (status: string, id: string) => ({ status, item: { id, recipient: "pip", body: `Step ${id}`, subject: `Step ${id}`, created_at: "2026-12-30T09:00:00Z" } });
const work = (...statuses: string[]) => jobThreads({ jobs: [], lead: "bracken", deliveries: [], live: [{ id: "turn", at: 1, steps: statuses.map((s, i) => step(s, String(i))) as never }] })[0];
const rows = (t: ReturnType<typeof thread>, deliveries: Delivery[] = [], progress: never[] = [], demo = false) =>
  recordRows(t, threadEntries(t, { deliveries, progress, approvals: [], demo }, []), { demo, now: Date.parse("2026-12-30T09:11:00Z"), hob: id => id });

it("says where each state stands, with a percent only when the hob gave one", () => {
  expect(jobIntro(thread({ state: "queued" }), "Fern")).toBe("Queued. Fern hasn’t started yet.");
  expect(jobIntro(thread(), "Fern")).toBe("Fern is working on it.");
  expect(jobIntro(thread(), "Fern", [{ job: "scan", bot: "fern", team: "hollow", step: "Reading", updated: "" }])).toBe("Reading");
  expect(jobIntro(thread(), "Fern", [{ job: "scan", bot: "fern", team: "hollow", step: "Reading", percent: 40, updated: "" }])).toBe("Reading · 40%");
  expect(jobIntro(thread({ state: "waiting" }), "Fern")).toBe("Waiting for you.");
  expect(jobIntro(thread({ state: "uncertain" }), "Fern")).toBe("Fern needs you to check a step.");
  expect(jobIntro(thread({ state: "failed" }), "Fern")).toBe("Fern couldn’t finish this.");
  expect(jobIntro(thread({ state: "cancelled" }), "Fern")).toBe("Stopped.");
  expect(jobIntro(thread({ state: "denied" }), "Fern")).toBe("Stopped. Permission was denied.");
});

it("counts steps only for work the lead shared out", () => {
  expect(jobIntro(work("done", "waiting"), "Bracken")).toBe("1 of 2 steps done. Waiting for you.");
  expect(jobIntro(work("done"), "Bracken")).toBe("1 of 1 step done.");
  expect(rows(work("done", "working")).map(r => [r.title, r.end])).toEqual([["Step 0", "Done"], ["Step 1", "Running"]]);
  // A plain job has no steps to show, only what happened.
  expect(rows(thread()).map(r => r.title)).toEqual(["fern took this job"]);
});

it("lists progress, a pending answer, each delivery version and the execution record", () => {
  const delivery = (id: string, version: number): Delivery => ({ id, title: "Report", kind: "result", text: "", bot: "fern", team: "hollow", date: "2026-12-30T10:00:00Z", artifact: "r", version, job: "scan", read: false } as Delivery);
  const found = rows(thread({ state: "waiting", task: "task-1" }), [delivery("a", 1), delivery("b", 2)], [{ job: "scan", bot: "fern", step: "Reading", percent: 5, updated: "2026-12-30T09:10:00Z" }] as never);
  expect(found.map(r => r.title)).toEqual(["fern took this job", "Needs your answer", "Reading", "Report", "Report", "Execution record"]);
  expect(found[2].end).toBe("5%");
  expect(found[3].detail).toContain("Version 1");
  expect(found[4].link).toEqual({ to: "/inbox/b", label: "Read", name: "Read Report" });
  expect(found.at(-1)!.link!.to).toBe("/approvals/task-1");
  expect(rows(thread({ state: "uncertain", task: "t" })).at(-1)!.link!.name).toBe("Inspect task recovery");
  expect(rows(thread({ task: "sample" }), [], [], true).at(-1)).toMatchObject({ detail: "Sample permission" });
});

it("keeps the sample's marker out of the request", () => {
  const entries = threadEntries(thread(), { deliveries: [], approvals: [], demo: true }, []);
  expect(entries[0]).toMatchObject({ kind: "request", text: "Compare them" });
});

it("says where a job came from and links what still exists", () => {
  const known = { jobs: [job({ id: "old", number: 7 })], artifacts: [{ id: "r", title: "Pricing", bot: "fern", team: "hollow", versions: [] }], lead: "bracken" };
  expect(jobSource(job({ origin: "schedule:x" }), known)).toEqual({ words: "From a schedule", to: "/schedules", asked: false, by: "Schedule" });
  expect(jobSource(job({ origin: "monitor:x" }), known).words).toBe("From a watch");
  expect(jobSource(job({ origin: "retry:old" }), known)).toEqual({ words: "Started again from HOB-7", to: "/jobs/old", asked: true });
  expect(jobSource(job({ origin: "retry:gone" }), known)).toEqual({ words: "Started again", to: undefined, asked: true });
  expect(jobSource(job({ origin: "revise:r" }), known)).toEqual({ words: "Changes to Pricing", to: "/artifacts/r", asked: true });
  expect(jobSource(job({ origin: "handoff:gone" }), known).to).toBeUndefined();
  expect(jobSource(job(), known).words).toBe("Assignment");
  expect(jobSource(undefined, known)).toEqual({ words: "From the main chat", to: "/bots/bracken", asked: true });
});

it("counts every step that failed or stopped, queued ones or not", () => {
  expect(jobIntro(work("failed", "failed"), "Bracken")).toBe("0 of 2 steps done. 2 could not finish.");
  expect(jobIntro(work("failed", "queued"), "Bracken")).toBe("0 of 2 steps done. One could not finish. Queued.");
  expect(jobIntro(work("done", "stopped"), "Bracken")).toBe("1 of 2 steps done. Stopped.");
});

it("never shows old progress as current", () => {
  const progress = [{ job: "scan", bot: "fern", team: "hollow", step: "Reading", percent: 40, updated: "2026-12-30T09:01:00Z" }];
  const now = Date.parse("2026-12-30T09:11:00Z");
  expect(jobIntro(thread(), "Fern", progress, { now })).toBe("Reading · no update for 10m");
  expect(rows(thread(), [], progress as never[])[1]).toMatchObject({ title: "Reading", detail: "fern · no update for 10m", end: undefined });
});

it("says a stop has been asked for", () => {
  expect(jobIntro(thread(), "Fern", null, { stopping: true })).toBe("Asked to stop.");
});

it("puts Review on a waiting request, and Answer in place for the sample", () => {
  const real = rows(thread({ state: "waiting", task: "task-1" }));
  expect(real.find(r => r.title === "Needs your answer")!.link).toMatchObject({ to: "/approvals/task-1", label: "Review" });
  const sample = rows(thread({ state: "waiting", task: "sample" }), [], [], true).find(r => r.title === "Needs your answer")!;
  expect(sample.answer).toBe(true);
  expect(sample.link).toBeUndefined();
});

it("puts Review on a waiting step", () => {
  const live = jobThreads({ jobs: [], lead: "bracken", deliveries: [], live: [{ id: "turn", at: 1, steps: [{ ...step("waiting", "1"), approval: { id: "task-9" } }] as never }] })[0];
  expect(rows(live)[0].link).toMatchObject({ to: "/approvals/task-9", label: "Review" });
});
