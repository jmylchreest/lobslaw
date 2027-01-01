import { expect, it } from "vitest";
import type { InboxItem, TaskApproval } from "../api";
import type { DailyAgenda, Delivery, Job, Routine, Snapshot } from "./model";
import { comingUp, hourIn, laterRows, newForYou, underway } from "./today";

const now = Date.parse("2026-12-09T12:00:00Z");
const job = (id: string, fields: Partial<Job> = {}): Job => ({ id, title: id, outcome: "", bot: "fern", team: "ours", context: "", formats: [], created: "2026-12-09T11:50:00Z", state: "waiting", ...fields });
const delivery = (id: string, fields: Partial<Delivery> = {}): Delivery => ({ id, title: id, kind: "result", text: "", bot: "fern", team: "ours", date: "2026-12-09T08:05:00Z", read: false, archived: false, ...fields });
const routine = (id: string, next: string, fields: Partial<Routine> = {}): Routine => ({ id, title: id, outcome: "", bot: "fern", team: "ours", context: "", formats: [], cadence: "daily", time: "06:30", timezone: "UTC", paused: false, next, ...fields });
const work = (id: string, fields: Partial<InboxItem> = {}): InboxItem => ({ id, recipient: "fern", sender: "bot:bracken", kind: "task", status: "claimed", subject: id, priority: 0, attempts: 0, origin_turn_id: "turn-1", created_at: "2026-12-09T11:00:00Z", ...fields });
const snapshot = (fields: Partial<Snapshot> = {}): Snapshot => ({ jobs: [], artifacts: [], deliveries: [], schedules: [], monitors: [], notes: {}, prefs: { timezone: "UTC", sound: false, quietStart: "", quietEnd: "", checksPaused: false }, last: "", demo: false, now: new Date(now).toISOString(), ...fields });

it("lists what is running, naming the current step of work the lead handed out as its job card does, and leaves what waits on you to Needs you", () => {
  const state = snapshot({ jobs: [
    job("report", { title: "Support report", state: "working" }),
    job("queued", { title: "Queued scan", state: "queued", bot: "bracken" }),
    job("waits", { state: "waiting" }),
    job("done", { state: "delivered" }),
    job("theirs", { state: "working", team: "theirs" }),
  ] });
  const activity = [
    work("check", { subject: "Check the notebook", status: "done" }),
    work("write", { subject: "Write it up", created_at: "2026-12-09T11:05:00Z" }),
    work("finished", { origin_turn_id: "turn-2", status: "done" }),
    work("blocked", { origin_turn_id: "turn-3", task_id: "task-1" }),
  ];
  const approvals = [{ id: "task-1", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING" } as TaskApproval];
  expect(underway(state, "ours", "bracken", ["bracken", "fern"], activity, approvals)).toEqual([
    { id: "report", bot: "fern", title: "Support report", to: "/jobs/report" },
    { id: "queued", bot: "bracken", title: "Queued scan", to: "/jobs/queued" },
    { id: "turn-1", bot: "fern", title: "Write it up", to: "/bots/bracken", step: "Step 2 of 2" },
  ]);
});

it("adds a fresh reported percent and its bar to running work, by job or by the turn that handed it out", () => {
  const updated = (seconds: number) => new Date(now - seconds * 1000).toISOString();
  const progress = [
    { turn: "turn-1", bot: "bracken", team: "ours", step: "Pip is writing it up", percent: 70, updated: updated(5) },
    { task: "task-9", job: "report", bot: "fern", team: "ours", step: "Reading the queue", percent: 40, updated: updated(6 * 60) },
  ];
  const state = snapshot({ jobs: [job("report", { title: "Support report", state: "working" })], progress });
  const activity = [work("check", { subject: "Check the notebook", status: "done" }), work("write", { subject: "Write it up" })];
  expect(underway(state, "ours", "bracken", ["bracken", "fern"], activity, [])).toEqual([
    { id: "report", bot: "fern", title: "Support report", to: "/jobs/report" },
    { id: "turn-1", bot: "fern", title: "Write it up", to: "/bots/bracken", step: "Step 2 of 2", percent: 70 },
  ]);
});

it("lists the next schedule runs in this workshop only", () => {
  const state = snapshot({ schedules: [
    routine("later", "2026-12-10T06:30:00Z"),
    routine("sooner", "2026-12-09T18:00:00Z"),
    routine("paused", "2026-12-09T13:00:00Z", { paused: true }),
    routine("theirs", "2026-12-09T13:00:00Z", { team: "theirs" }),
    routine("unset", "0001-01-01T00:00:00Z"),
  ] });
  expect(comingUp(state, "ours").map(run => run.id)).toEqual(["sooner", "later"]);
});

const agenda = (events: DailyAgenda["events"]): DailyAgenda => ({ events, complete: true, timezone: "UTC" });
const event = (title: string, start: string) => ({ title, start, allDay: false, calendar: "me" });

it("merges today's events and runs in time order", () => {
  const state = snapshot({ schedules: [routine("digest", "2026-12-09T17:00:00Z", { title: "Digest" })] });
  const day = laterRows(state, "ours", agenda([event("Dentist", "2026-12-09T18:15:00Z"), event("Call", "2026-12-09T16:30:00Z")]), now, "UTC");
  expect(day.title).toBe("Later today");
  expect(day.rows.map(row => [row.time, row.label])).toEqual([["16:30", "Call"], ["17:00", "Digest"], ["18:15", "Dentist"]]);
  expect(day.due).toBe(3);
});

it("stops calling it later once something earlier is listed, and names another day", () => {
  expect(laterRows(snapshot(), "ours", agenda([event("Standup", "2026-12-09T08:00:00Z")]), now, "UTC").title).toBe("Today");
  const state = snapshot({ schedules: [routine("brief", "2026-12-10T06:30:00Z")] });
  const next = laterRows(state, "ours", agenda([]), now, "UTC");
  expect(next.title).toBe("Coming up");
  expect(next.rows[0].time).toContain("06:30");
  expect(next.due).toBe(0);
});

it("keeps what is still to come when the day is full", () => {
  const events = [1, 2, 3, 4, 5].map(hour => event(`early ${hour}`, `2026-12-09T0${hour}:00:00Z`));
  const day = laterRows(snapshot(), "ours", agenda([...events, event("Call", "2026-12-09T16:30:00Z")]), now, "UTC");
  expect(day.rows).toHaveLength(5);
  expect(day.rows.at(-1)!.label).toBe("Call");
  expect(day.moreEvents).toBe(true);
});

it("offers unread work first, then what arrived today", () => {
  const state = snapshot({ deliveries: [
    delivery("brief", { title: "Workshop brief" }),
    delivery("faq", { title: "Questions", read: true }),
    delivery("archived", { archived: true }),
    delivery("foreign", { team: "theirs" }),
  ] });
  expect(newForYou(state, "ours", now)).toEqual({ title: "New for you", unread: true, items: [{ key: "brief", label: "Workshop brief", to: "/inbox/brief" }] });
  const read = newForYou(snapshot({ deliveries: [delivery("faq", { title: "Questions", read: true }), delivery("old", { read: true, date: "2026-12-07T07:00:00Z" })] }), "ours", now);
  expect([read.title, read.unread, read.items.map(item => item.key)]).toEqual(["Delivered today", false, ["faq"]]);
  expect(newForYou(snapshot(), "ours", now).items).toEqual([]);
});

it("leaves a one-off that has already run out of what is coming up", () => {
  const state = snapshot({ schedules: [
    routine("ran", "2026-12-01T09:00:00Z", { cadence: "once", completed: "2026-12-01T09:00:05Z" }),
    routine("zero", "2026-12-10T09:00:00Z", { completed: "0001-01-01T00:00:00Z" }),
    routine("next", "2026-12-11T09:00:00Z"),
  ] });
  expect(comingUp(state, "ours").map(run => run.id)).toEqual(["zero", "next"]);
});

it("dates a run a week or more away, where a weekday would mislead", () => {
  const day = laterRows(snapshot({ schedules: [routine("near", "2026-12-15T06:30:00Z"), routine("far", "2026-12-16T06:30:00Z")] }), "ours", agenda([]), now, "UTC");
  expect(day.rows.map(row => row.time)).toEqual(["Tue 06:30", "16 Dec 06:30"]);
});

it("lists every report on its own, even under one title, and every note", () => {
  const state = snapshot({ deliveries: [
    delivery("mon", { title: "Brief", artifact: "a", date: "2026-12-07T08:00:00Z" }),
    delivery("tue2", { title: "Brief", artifact: "b", date: "2026-12-09T09:00:00Z" }),
    delivery("tue1", { title: "Brief", artifact: "b", date: "2026-12-09T08:00:00Z" }),
    delivery("ping", { title: "Brief", kind: "update" }),
  ] });
  expect(newForYou(state, "ours", now).items.map(item => [item.key, item.label])).toEqual([["tue2", "Brief · 2 versions"], ["ping", "Brief"], ["mon", "Brief"]]);
});

it("leaves reminders out of Home's Files links and unread state unless they carry an artifact", () => {
  const ping = delivery("ping", { kind: "reminder" });
  expect(newForYou(snapshot({ deliveries: [ping] }), "ours", now)).toEqual({ title: "New for you", unread: false, items: [] });
  const state = snapshot({ deliveries: [ping, delivery("report", { kind: "reminder", artifact: "a" })] });
  expect(newForYou(state, "ours", now)).toMatchObject({ unread: true, items: [{ key: "report" }] });
});

it("keeps a meeting that may still be on when five runs follow it", () => {
  const state = snapshot({ schedules: [1, 2, 3, 4, 5].map(n => routine(`run ${n}`, `2026-12-09T1${n + 2}:00:00Z`)) });
  const day = laterRows(state, "ours", agenda([event("Workshop", "2026-12-09T09:00:00Z")]), now, "UTC");
  expect(day.rows[0].label).toBe("Workshop");
  expect(day.title).toBe("Today");
});

it("names the day of an event that began before today, and counts what is ahead", () => {
  const night = laterRows(snapshot(), "ours", agenda([event("Flight", "2026-12-08T22:00:00Z")]), now, "UTC");
  expect(night.rows[0].time).toMatch(/\D+ 22:00/);
  expect(night.due).toBe(0);
  expect(laterRows(snapshot(), "ours", agenda([event("Dentist", "2026-12-09T19:00:00Z")]), now, "UTC").due).toBe(1);
});

it("takes the hour from the named zone", () => {
  expect(hourIn(now, "UTC")).toBe(12);
  expect(hourIn(now, "Asia/Tokyo")).toBe(21);
});
