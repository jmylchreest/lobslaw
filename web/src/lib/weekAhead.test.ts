import { describe, expect, it, vi } from "vitest";
import { weekAhead, zoneInstant } from "./schedule";

type Input = Parameters<typeof weekAhead>[0][number];
const routine = (more: Partial<Input> = {}): Input => ({ id: "r", cadence: "daily", time: "09:00", timezone: "UTC", paused: false, next: "", ...more });
const at = (iso: string) => Date.parse(iso);
const iso = (value: number) => new Date(value).toISOString().slice(0, 16) + "Z";
const runs = (input: Input, now: string, zone = "UTC") => weekAhead([input], zone, at(now)).flatMap(day => day.runs);
const shown = (input: Input, now: string, zone = "UTC") => runs(input, now, zone).map(run => `${run.day.slice(5)} ${run.time}`);
const instants = (input: Input, now: string, zone = "UTC") => runs(input, now, zone).map(run => iso(run.at));

// Wednesday.
const NOW = "2026-12-30T08:00:00Z";

describe("weekAhead", () => {
  it("lists seven days from today, over a year end", () => {
    expect(weekAhead([], "UTC", at(NOW)).map(day => day.date)).toEqual(
      ["2026-12-30", "2026-12-31", "2027-01-01", "2027-01-02", "2027-01-03", "2027-01-04", "2027-01-05"]);
  });

  it("repeats each cadence on its own days", () => {
    expect(shown(routine(), NOW)).toEqual(["12-30 09:00", "12-31 09:00", "01-01 09:00", "01-02 09:00", "01-03 09:00", "01-04 09:00", "01-05 09:00"]);
    expect(shown(routine({ cadence: "weekdays" }), NOW)).toEqual(["12-30 09:00", "12-31 09:00", "01-01 09:00", "01-04 09:00", "01-05 09:00"]);
    expect(shown(routine({ cadence: "weekly" }), NOW)).toEqual(["01-04 09:00"]);
    expect(shown(routine({ cadence: "custom", days: [0, 4] }), NOW)).toEqual(["12-31 09:00", "01-03 09:00"]);
  });

  it("leaves out a time already past today", () => {
    expect(shown(routine(), "2026-12-30T09:00:00Z")[0]).toBe("12-31 09:00");
  });

  it("starts at the server's next run", () => {
    expect(shown(routine({ next: "2027-01-02T09:00:00Z" }), NOW)).toEqual(["01-02 09:00", "01-03 09:00", "01-04 09:00", "01-05 09:00"]);
  });

  it("shows a one-off once, and nothing beyond the week", () => {
    expect(shown(routine({ cadence: "once", date: "2027-01-03" }), NOW)).toEqual(["01-03 09:00"]);
    expect(shown(routine({ cadence: "once", date: "2027-01-06" }), NOW)).toEqual([]);
  });

  it("marks a paused schedule, whatever its old next run", () => {
    const paused = runs(routine({ paused: true, next: "2027-03-01T09:00:00Z" }), NOW);
    expect(paused).toHaveLength(7);
    expect(paused.every(run => run.paused)).toBe(true);
  });

  it("has nothing for a finished schedule", () => {
    expect(shown(routine({ cadence: "once", date: "2027-01-03", completed: "2026-12-29T09:00:00Z" }), NOW)).toEqual([]);
    expect(shown(routine({ completed: "0001-01-01T00:00:00Z" }), NOW)).toHaveLength(7);
  });

  it("says a test schedule repeats on every day", () => {
    expect(runs(routine({ cadence: "quick" }), NOW).map(run => run.time)).toEqual(Array(7).fill(""));
  });

  it("keeps the clock time when London goes forward", () => {
    expect(instants(routine({ timezone: "Europe/London" }), "2027-03-27T00:00:00Z", "Europe/London").slice(0, 3))
      .toEqual(["2027-03-27T09:00Z", "2027-03-28T08:00Z", "2027-03-29T08:00Z"]);
  });

  it("keeps the clock time when London goes back", () => {
    expect(instants(routine({ timezone: "Europe/London" }), "2027-10-30T00:00:00Z", "Europe/London").slice(0, 2))
      .toEqual(["2027-10-30T08:00Z", "2027-10-31T09:00Z"]);
  });

  it("keeps the clock time when New York changes", () => {
    const york = routine({ timezone: "America/New_York" });
    expect(instants(york, "2027-03-13T00:00:00Z", "America/New_York").slice(0, 2)).toEqual(["2027-03-13T14:00Z", "2027-03-14T13:00Z"]);
    expect(instants(york, "2027-11-06T00:00:00Z", "America/New_York").slice(0, 2)).toEqual(["2027-11-06T13:00Z", "2027-11-07T14:00Z"]);
  });

  it("skips a day whose time does not exist", () => {
    expect(zoneInstant("2027-03-28", "01:30", "Europe/London")).toBeUndefined();
    expect(zoneInstant("2027-03-14", "02:30", "America/New_York")).toBeUndefined();
    expect(shown(routine({ time: "01:30", timezone: "Europe/London" }), "2027-03-27T00:00:00Z", "Europe/London").slice(0, 2))
      .toEqual(["03-27 01:30", "03-29 01:30"]);
  });

  // The same choices as Go's time.Date, which the server uses.
  it("runs once when a time happens twice", () => {
    expect(iso(zoneInstant("2027-10-31", "01:30", "Europe/London")!)).toBe("2027-10-31T01:30Z");
    expect(iso(zoneInstant("2027-11-07", "01:30", "America/New_York")!)).toBe("2027-11-07T05:30Z");
    expect(shown(routine({ time: "01:30", timezone: "Europe/London" }), "2027-10-30T12:00:00Z", "Europe/London").filter(run => run.startsWith("10-31")))
      .toEqual(["10-31 01:30"]);
  });

  it("puts another zone's run on the workspace's day", () => {
    const tokyo = routine({ cadence: "weekly", time: "08:00", timezone: "Asia/Tokyo" });
    expect(shown(tokyo, NOW, "Europe/London")).toEqual(["01-03 23:00"]);
    const york = routine({ cadence: "once", date: "2027-01-05", time: "22:00", timezone: "America/New_York" });
    expect(shown(york, NOW, "Europe/London")).toEqual([]);
    expect(shown({ ...york, date: "2026-12-29" }, "2026-12-30T01:00:00Z", "Europe/London")).toEqual(["12-30 03:00"]);
  });

  it("adds only the next run of a routine that gives no more", () => {
    const days = weekAhead([], "UTC", at(NOW), [{ id: "bot", next: "2027-01-01T07:00:00Z" }, { id: "gone", next: "2026-12-29T07:00:00Z" }]);
    expect(days.flatMap(day => day.runs).map(run => `${run.id} ${run.day} ${run.time}`)).toEqual(["bot 2027-01-01 07:00"]);
  });

  it("orders a day by time across schedules", () => {
    const [today] = weekAhead([routine({ id: "late", time: "17:00" }), routine({ id: "early" })], "UTC", at(NOW));
    expect(today.runs.map(run => run.id)).toEqual(["early", "late"]);
  });
});

describe("weekAhead with timings the browser can't read", () => {
  it("takes a one-digit hour", () => {
    expect(shown(routine({ time: "9:00" }), NOW)).toHaveLength(7);
    expect(shown(routine({ time: "9:00" }), NOW)[0]).toBe("12-30 09:00");
  });

  it.each(["posixrules", "Factory", "Local", "Mars/Olympus"])("shows only the server's next run in %s", timezone => {
    expect(shown(routine({ timezone, next: "2027-01-01T07:00:00Z" }), NOW)).toEqual(["01-01 07:00"]);
    expect(shown(routine({ timezone, next: "2027-01-01T07:00:00Z", paused: true }), NOW)).toEqual([]);
    expect(zoneInstant("2027-01-01", "09:00", timezone)).toBeUndefined();
  });

  it.each(["", "soon"])("never throws on the time %j", time => {
    expect(() => runs(routine({ time, next: "nonsense", date: "nonsense" }), NOW)).not.toThrow();
  });
});

it("makes one formatter for each zone, however many schedules", () => {
  const made = vi.spyOn(Intl, "DateTimeFormat");
  weekAhead(Array.from({ length: 100 }, (_, i) => routine({ id: `${i}`, timezone: "Pacific/Auckland" })), "Pacific/Fiji", at(NOW));
  expect(made.mock.calls.length).toBeLessThanOrEqual(2);
  made.mockRestore();
});
