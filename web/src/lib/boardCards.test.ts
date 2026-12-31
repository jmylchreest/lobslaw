import { describe, expect, it } from "vitest";
import type { InboxItem } from "../api";
import { boardAge, boardCard, boardColumn, boardColumns, boardHasHob, boardHob, inBoardTime } from "./boardCards";
import { jobThreads, type JobThread } from "./jobThreads";
import type { LiveJob } from "./liveJobs";
import type { Job, Progress } from "./model";

// Local times, since "today" on the Board is the reader's own day.
const local = (day: number, hour: number, minute = 0) => new Date(2026, 11, day, hour, minute).getTime();
const now = local(10, 9);
const iso = (at: number) => new Date(at).toISOString();
const job = (fields: Partial<Job> = {}): Job => ({ id: "scan", title: "Pricing scan", outcome: "Compare", bot: "fern", team: "hollow", context: "", formats: [], created: iso(local(10, 8)), state: "working", ...fields });
const item = (fields: Partial<InboxItem>): InboxItem => ({ id: "i", recipient: "fern", sender: "bot:bracken", kind: "task", status: "claimed", subject: "Read the notebook", origin_turn_id: "turn-1", created_at: iso(local(10, 8)), ...fields } as InboxItem);
const live = (steps: LiveJob["steps"], id = "turn-1"): LiveJob => ({ id, steps, at: Date.parse(steps[0].item.created_at ?? "") });
const threadsOf = (jobs: Job[], work: LiveJob[] = []) => jobThreads({ jobs, live: work, lead: "bracken", deliveries: [] });
const one = (fields: Partial<Job>) => threadsOf([job(fields)])[0];

const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;

describe("the Board's columns", () => {
  it("puts waiting work in Needs you, open work in In progress and finished work, however it ended, in Finished", () => {
    expect(boardColumn(one({ state: "waiting", task: "t" }))).toBe("needs");
    expect(boardColumn(one({ state: "uncertain", task: "t" }))).toBe("needs");
    expect(boardColumn(one({ state: "working" }))).toBe("progress");
    expect(boardColumn(one({ state: "queued" }))).toBe("progress");
    expect(boardColumn(one({ state: "delivered" }))).toBe("done");
    for (const state of ["failed", "cancelled", "denied"]) expect(boardColumn(one({ state }))).toBe("done");
  });

  it("keeps a chat turn waiting on any step among the waiting", () => {
    const [thread] = threadsOf([], [live([{ item: item({}), status: "done" }, { item: item({ id: "j", recipient: "pip" }), status: "waiting" }])]);
    expect(boardColumn(thread)).toBe("needs");
  });
});

describe("the job filters", () => {
  it("narrows finished work by when it ended, and never hides an open job", () => {
    const endedAt = (ended: number) => one({ state: "delivered", created: iso(local(1, 8)), ended: iso(ended) });
    const today = endedAt(local(10, 0, 1)), lastWeek = endedAt(local(4, 10)), older = endedAt(local(1, 10));
    expect(inBoardTime(one({ created: iso(local(1, 8)) }), "today", now, zone)).toBe(true);
    expect([today, lastWeek, older].map(t => inBoardTime(t, "today", now, zone))).toEqual([true, false, false]);
    expect([today, lastWeek, older].map(t => inBoardTime(t, "week", now, zone))).toEqual([true, true, false]);
    expect([today, lastWeek, older].map(t => inBoardTime(t, "all", now, zone))).toEqual([true, true, true]);
  });

  it("takes today from the workspace's zone, not the browser's", () => {
    const at = Date.parse("2026-12-09T12:00:00Z"), ended = Date.parse("2026-12-08T23:30:00Z");
    expect(inBoardTime({ ended }, "today", at, "Asia/Tokyo")).toBe(true);
    expect(inBoardTime({ ended }, "today", at, "UTC")).toBe(false);
  });

  it("narrows finished work by when it ended, and keeps how it ended", () => {
    const threads = threadsOf([
      job({ id: "denied-today", state: "denied", created: iso(local(1, 8)), ended: iso(local(10, 8)) }),
      job({ id: "failed-tuesday", state: "failed", created: iso(local(1, 8)), ended: iso(local(8, 8)) }),
      job({ id: "stopped-long-ago", state: "cancelled", created: iso(local(1, 8)), ended: iso(local(1, 9)) }),
      job({ id: "done-today", state: "delivered", created: iso(local(10, 6)), ended: iso(local(10, 7)) }),
      job({ id: "still-open", created: iso(local(1, 8)) }),
    ]);
    const done = (time: "today" | "week" | "all") => boardColumns(threads, { time, hob: "", now, zone }).done.map(({ thread }) => [thread.id, thread.state]);
    const today = [["denied-today", "denied"], ["done-today", "done"]], week = [...today, ["failed-tuesday", "failed"]];
    expect(done("today")).toEqual(today);
    expect(done("week")).toEqual(week);
    expect(done("all")).toEqual([...week, ["stopped-long-ago", "stopped"]]);
  });

  it("matches a hob that owns the job or holds any step of it, and every hob when none is chosen", () => {
    const [handed] = threadsOf([], [live([{ item: item({ recipient: "fern" }), status: "done" }, { item: item({ id: "j", recipient: "pip" }), status: "working" }])]);
    expect(["", "bracken", "fern", "pip", "moss"].map(hob => boardHasHob(handed, hob))).toEqual([true, true, true, true, false]);
    expect(["", "fern", "pip"].map(hob => boardHasHob(one({}), hob))).toEqual([true, true, false]);
  });

  it("applies both filters to every column and orders each column", () => {
    const threads = threadsOf([
      job({ id: "old-wait", state: "waiting", task: "t1", created: iso(local(8, 9)) }),
      job({ id: "new-wait", state: "waiting", task: "t2", created: iso(local(10, 7)) }),
      job({ id: "pip-work", bot: "pip", created: iso(local(10, 6)) }),
      job({ id: "month-old", created: iso(local(1, 6)) }),
      job({ id: "done-early", state: "delivered", created: iso(local(10, 1)) }),
      job({ id: "done-late", state: "delivered", created: iso(local(10, 5)) }),
    ]);
    const ids = (columns: ReturnType<typeof boardColumns>) => Object.fromEntries(Object.entries(columns).map(([key, cards]) => [key, cards.map(card => card.thread.id)]));
    expect(ids(boardColumns(threads, { time: "week", hob: "", now, zone }))).toEqual({ needs: ["new-wait", "old-wait"], progress: ["pip-work", "month-old"], done: ["done-late", "done-early"] });
    expect(ids(boardColumns(threads, { time: "all", hob: "", now, zone })).progress).toEqual(["pip-work", "month-old"]);
    expect(ids(boardColumns(threads, { time: "today", hob: "", now, zone }))).toEqual({ needs: ["new-wait", "old-wait"], progress: ["pip-work", "month-old"], done: ["done-late", "done-early"] });
    expect(ids(boardColumns(threads, { time: "all", hob: "pip", now, zone }))).toEqual({ needs: [], progress: ["pip-work"], done: [] });
  });
});

describe("a listed job", () => {
  const report = (fields: Partial<Progress>): Progress => ({ bot: "pip", team: "hollow", step: "section 2 of 3", updated: iso(now - 12_000), ...fields });

  it("carries the server's job number, and none for work started in chat", () => {
    const [numbered] = threadsOf([job({ number: 142 })]);
    expect(boardCard(numbered, "progress", [], now).label).toBe("HOB-142");
    expect(boardCard(one({}), "progress", [], now).label).toBeUndefined();
    const [chat] = threadsOf([], [live([{ item: item({}), status: "working" }])]);
    expect(boardCard(chat, "progress", [], now).label).toBeUndefined();
  });

  it("shows the hob's latest percent and step for its job, and when it last moved", () => {
    const thread = one({ id: "scan", bot: "pip" });
    const card = boardCard(thread, "progress", [report({ job: "other", percent: 10 }), report({ job: "scan", percent: 62 })], now);
    expect([card.percent, card.step, card.hob, card.moved]).toEqual([62, "section 2 of 3", "pip", now - 12_000]);
    expect(boardAge(card.moved, now)).toBe("12s ago");
  });

  it("drops a stale report's percent and step, and shows a step fraction for work handed out in steps", () => {
    const stale = boardCard(one({ id: "scan" }), "progress", [report({ job: "scan", percent: 62, updated: iso(now - 6 * 60_000) })], now);
    expect([stale.percent, stale.step]).toEqual([undefined, undefined]);
    const [handed] = threadsOf([], [live([{ item: item({ recipient: "fern" }), status: "done" }, { item: item({ id: "j", recipient: "pip", task_id: "t9" }), status: "working" }])]);
    const card = boardCard(handed, "progress", [report({ task: "t9", percent: undefined })], now);
    expect([card.fraction, card.hob, card.percent, card.step]).toEqual(["2/2", "pip", undefined, "section 2 of 3"]);
  });

  it("names the hob doing the work now", () => {
    expect(boardHob({ bot: "fern" } as JobThread)).toBe("fern");
    const [handed] = threadsOf([], [live([{ item: item({ recipient: "fern" }), status: "done" }, { item: item({ id: "j", recipient: "pip" }), status: "waiting" }])]);
    expect(boardHob(handed)).toBe("pip");
  });

  it("ages in short words", () => {
    expect([0, 12_000, 3 * 60_000, 2 * 3_600_000, 4 * 86_400_000].map(ago => boardAge(now - ago, now))).toEqual(["now", "12s ago", "3m ago", "2h ago", "4d ago"]);
  });
});

it("files an ended job with no end time by when it started", () => {
  const old = { open: false, at: Date.parse("2026-01-01T12:00:00Z") };
  expect(inBoardTime(old, "today", Date.parse("2026-12-09T12:00:00Z"), "UTC")).toBe(false);
});
