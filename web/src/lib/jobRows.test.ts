import { expect, it } from "vitest";
import { boardColumns } from "../hearth/boardCards";
import { jobThreads } from "../hearth/jobThreads";
import type { Job, Snapshot } from "../hearth/model";
import { jobRow, waited } from "./jobRows";

const now = Date.parse("2026-12-30T12:00:00Z");
const ago = (minutes: number) => new Date(now - minutes * 60_000).toISOString();
const job = (extra: Partial<Job>): Job => ({ id: "j", request: "r", title: "Scan", outcome: "", context: "", bot: "fern", team: "hollow", formats: [], created: ago(10), state: "working", number: 4, ...extra } as Job);

function row(extra: Partial<Job>, state: Partial<Snapshot> = {}, progress?: Snapshot["progress"]) {
  const threads = jobThreads({ jobs: [job(extra)], live: [], deliveries: state.deliveries ?? [] });
  const [card] = Object.values(boardColumns(threads, { time: "all", hob: "", progress, now })).flat();
  return jobRow(card, { name: "Fern", state: state as Snapshot, approvals: [], now });
}

it("says what a waiting job asks, and for how long", () => {
  expect(row({ state: "waiting", task: "t" })).toMatchObject({ tone: "attention", detail: "HOB-4 · Fern needs your approval", end: "10 min", to: "/threads/j" });
  expect(row({ state: "uncertain" }).detail).toContain("may have run");
});

it("shows a running job's latest step, figure and age", () => {
  const progress = [{ job: "j", bot: "fern", team: "hollow", step: "Reading", percent: 40, updated: ago(2) }];
  expect(row({}, {}, progress)).toMatchObject({ tone: "running", detail: "HOB-4 · Reading · 2m ago", end: "40%" });
  expect(row({ state: "queued" })).toMatchObject({ detail: "HOB-4 · Queued", end: "10m ago" });
});

it("says whether a finished job was done, denied, stopped or failed", () => {
  const done = row({ state: "delivered", ended: ago(1), delivery: "d" }, {
    deliveries: [{ id: "d", title: "Scan", kind: "result", text: "", bot: "fern", team: "hollow", date: ago(1), artifact: "a", version: 1, read: false, archived: false }],
    artifacts: [{ id: "a", title: "Scan", bot: "fern", team: "hollow", versions: [{ number: 1, text: "", date: ago(1), job: "j", files: [{ name: "a.pdf", format: "pdf", size: 1 }, { name: "a.csv", format: "csv", size: 1 }] }] }],
  });
  expect(done.detail).toBe("HOB-4 · Done · Report, PDF and CSV");
  expect(done.tone).toBeUndefined();
  expect(row({ state: "failed", error: "No answer", ended: ago(1) })).toMatchObject({ tone: "failed", end: "Failed", detail: expect.stringContaining("No answer") });
  expect(row({ state: "cancelled", ended: ago(1) }).end).toBe("Stopped");
  expect(row({ state: "denied", ended: ago(1) }).end).toBe("Denied");
});

it("counts a wait in the largest whole unit", () => {
  expect([0, 1, 59, 60, 1439, 1440, 2880].map(minutes => waited(now - minutes * 60_000, now)))
    .toEqual(["now", "1 min", "59 min", "1 h", "23 h", "1 day", "2 days"]);
});
