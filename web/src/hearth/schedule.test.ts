import { afterEach, describe, expect, it, vi } from "vitest";
import type { JobInput, Routine } from "./model";
import { cadencePhrase,
  deliveryPhrase,
  routineFrequency,
  runLabel,
  scheduleRequest,
  scheduleSentence,
  scheduleZone,
  sentenceText,
  timingProblem,
  zoneDate,
  zoneOptions,
  type ScheduleTimingForm,
  nowSentence,
} from "./schedule";

const job: JobInput = { title: "Queue digest", outcome: "Summarise the queue", bot: "fern", team: "team", context: "", formats: ["pdf"] };
const form = (change: Partial<ScheduleTimingForm> = {}): ScheduleTimingForm => ({
  cadence: "daily", time: "06:30", date: "2026-12-24", days: [], zone: "Europe/London", ...change,
});
const sentence = (change: Partial<ScheduleTimingForm>, formats: string[] = ["pdf"]) =>
  sentenceText(scheduleSentence({ who: "Fern", title: "Queue digest", form: form(change), formats }));

afterEach(() => vi.restoreAllMocks());

describe("the Summary sentence", () => {
  it.each<[Partial<ScheduleTimingForm>, string]>([
    [{ cadence: "daily" }, "Fern runs “Queue digest” every day at 06:30 Europe/London time and leaves a PDF in your Inbox."],
    [{ cadence: "weekdays" }, "Fern runs “Queue digest” every weekday at 06:30 Europe/London time and leaves a PDF in your Inbox."],
    [{ cadence: "weekly" }, "Fern runs “Queue digest” every Monday at 06:30 Europe/London time and leaves a PDF in your Inbox."],
    [{ cadence: "once" }, "Fern runs “Queue digest” once, on Thursday 24 December 2026, at 06:30 Europe/London time and leaves a PDF in your Inbox."],
    [{ cadence: "once", date: "" }, "Fern runs “Queue digest” once, on a date you choose, at 06:30 Europe/London time and leaves a PDF in your Inbox."],
    [{ cadence: "custom", days: [5, 1, 3] }, "Fern runs “Queue digest” on Mondays, Wednesdays and Fridays at 06:30 Europe/London time and leaves a PDF in your Inbox."],
    [{ cadence: "custom", days: [0] }, "Fern runs “Queue digest” on Sundays at 06:30 Europe/London time and leaves a PDF in your Inbox."],
    [{ cadence: "quick" }, "Fern runs “Queue digest” every 30 seconds, as a test (times in Europe/London) and leaves a PDF in your Inbox."],
  ])("reads %o in words", (change, text) => {
    expect(sentence(change)).toBe(text);
  });

  it("always names the zone the server will use", () => {
    for (const cadence of ["quick", "daily", "weekdays", "weekly", "once", "custom"] as const)
      expect(sentence({ cadence, zone: "America/Chicago", days: [2] })).toContain("America/Chicago");
  });

  it("bolds who, when and what lands", () => {
    const parts = scheduleSentence({ who: "Fern", title: "", form: form(), formats: [] });
    expect(parts.filter(part => part.strong).map(part => part.text)).toEqual(["Fern", "every day at 06:30", "a note in your Inbox"]);
    expect(sentenceText(parts)).toBe("Fern runs this job every day at 06:30 Europe/London time and leaves a note in your Inbox.");
  });

  it.each([
    [[], "a note in your Inbox"],
    [["csv"], "a CSV in your Inbox"],
    [["md"], "a Markdown file in your Inbox"],
    [["csv", "pdf"], "PDF and CSV files in your Inbox"],
    [["md", "csv", "pdf"], "PDF, CSV and Markdown files in your Inbox"],
  ])("describes %o as %s", (formats, text) => {
    expect(deliveryPhrase(formats)).toBe(text);
  });

  it("reads a one-off date as a calendar date, whatever the machine's zone", () => {
    expect(cadencePhrase(form({ cadence: "once", date: "2027-01-01" }))).toBe("once, on Friday 1 January 2027, at 06:30");
  });
});

describe("the request body", () => {
  it.each(["daily", "weekdays", "weekly", "quick"] as const)("sends %s without a date or days", (cadence) => {
    expect(scheduleRequest(job, form({ cadence, days: [1] }))).toEqual({ ...job, cadence, time: "06:30", timezone: "Europe/London" });
  });

  it("sends a one-off date and no days", () => {
    expect(scheduleRequest(job, form({ cadence: "once", days: [1] }))).toEqual({ ...job, cadence: "once", date: "2026-12-24", time: "06:30", timezone: "Europe/London" });
  });

  it("sends custom days in ascending order and no date", () => {
    expect(scheduleRequest(job, form({ cadence: "custom", days: [5, 0, 3] }))).toEqual({ ...job, cadence: "custom", days: [0, 3, 5], time: "06:30", timezone: "Europe/London" });
  });

  it("names what is missing before the timing can be saved", () => {
    expect(timingProblem(form({ cadence: "once", date: "" }))).toBe("Choose a date.");
    expect(timingProblem(form({ cadence: "custom" }))).toBe("Choose at least one day.");
    expect(timingProblem(form({ time: "" }))).toBe("Choose a time.");
    expect(timingProblem(form({ cadence: "quick", time: "" }))).toBe("");
    expect(timingProblem(form({ cadence: "custom", days: [2] }))).toBe("");
  });
});

describe("the time zone control", () => {
  const browser = (timeZone: string) =>
    vi.spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions").mockReturnValue({ timeZone } as Intl.ResolvedDateTimeFormatOptions);

  it.each([undefined, "", "Local", "+01:00", "Not/AZone"])("starts from the browser's zone when the saved zone is %o", (saved) => {
    browser("America/Chicago");
    expect(scheduleZone(saved)).toBe("America/Chicago");
  });

  it("starts from a valid saved zone", () => {
    browser("America/Chicago");
    expect(scheduleZone("Asia/Tokyo")).toBe("Asia/Tokyo");
  });

  it("falls back to UTC, never an empty zone, when the browser cannot name one", () => {
    browser("");
    expect(scheduleZone("")).toBe("UTC");
    browser("Local");
    expect(scheduleZone(undefined)).toBe("UTC");
  });

  it("offers only named zones, always including the current one", () => {
    const zones = zoneOptions("Europe/London", () => ["Europe/Paris", "", "Bad Zone", "America/Chicago"]);
    expect(zones).toEqual(["America/Chicago", "Europe/London", "Europe/Paris", "UTC"]);
    expect(zones).not.toContain("");
  });

  it("still offers the current zone and UTC when the browser cannot list zones", () => {
    expect(zoneOptions("Asia/Tokyo", () => { throw new RangeError("unsupported"); })).toEqual(["Asia/Tokyo", "UTC"]);
  });

  it("dates a one-off in the schedule's zone", () => {
    const now = Date.UTC(2026, 11, 9, 23, 30);
    expect(zoneDate("Europe/London", 0, now)).toBe("2026-12-09");
    expect(zoneDate("Asia/Tokyo", 0, now)).toBe("2026-12-10");
    expect(zoneDate("Asia/Tokyo", 1, now)).toBe("2026-12-11");
  });
});

describe("schedule labels", () => {
  type Listed = Pick<Routine, "cadence" | "time" | "date" | "days" | "timezone">;
  it.each<[Listed, string]>([
    [{ cadence: "quick", time: "06:30", timezone: "Europe/London" }, "Every 30 seconds, as a test"],
    [{ cadence: "daily", time: "06:30", timezone: "Europe/London" }, "Every day at 06:30"],
    [{ cadence: "weekdays", time: "06:30", timezone: "Europe/London" }, "Every weekday at 06:30"],
    [{ cadence: "weekly", time: "06:30", timezone: "Europe/London" }, "Every Monday at 06:30"],
    [{ cadence: "once", time: "06:30", date: "2026-12-24", timezone: "Europe/London" }, "Once, on Thursday 24 December 2026, at 06:30"],
    [{ cadence: "custom", time: "07:00", days: [0, 1, 3], timezone: "Europe/London" }, "On Mondays, Wednesdays and Sundays at 07:00"],
  ])("lists %o in the workspace's zone as %s", (routine, label) => {
    expect(routineFrequency(routine, "Europe/London")).toBe(label);
  });

  it.each<[Listed, string]>([
    [{ cadence: "daily", time: "06:30", timezone: "Asia/Tokyo" }, "Every day at 06:30 · Asia/Tokyo"],
    [{ cadence: "once", time: "09:00", date: "2027-01-15", timezone: "America/Chicago" }, "Once, on Friday 15 January 2027, at 09:00 · America/Chicago"],
    [{ cadence: "custom", time: "07:15", days: [4, 1], timezone: "America/Chicago" }, "On Mondays and Thursdays at 07:15 · America/Chicago"],
    // The server reads an unset zone as UTC.
    [{ cadence: "weekdays", time: "06:30", timezone: "" }, "Every weekday at 06:30 · UTC"],
    // Quick runs have no time of day to misread.
    [{ cadence: "quick", time: "06:30", timezone: "Asia/Tokyo" }, "Every 30 seconds, as a test"],
  ])("names a different zone: %o as %s", (routine, label) => {
    expect(routineFrequency(routine, "Europe/London")).toBe(label);
  });

  it("does not name UTC when the workspace is on UTC too", () => {
    expect(routineFrequency({ cadence: "daily", time: "06:30", timezone: "" }, "UTC")).toBe("Every day at 06:30");
  });

  it("shows runs in the schedule's zone", () => {
    expect(runLabel("2026-12-11T07:00:00Z", "Europe/London", "daily")).toBe("Fri 11 Dec");
    expect(runLabel("2026-12-11T03:00:00Z", "America/Chicago", "daily")).toBe("Thu 10 Dec");
    expect(runLabel("2026-12-11T07:00:30Z", "Europe/London", "quick")).toMatch(/^0?7:00:30/);
    // The month shows on the first chip and again only when it changes, judged in the schedule's zone.
    const runs = ["2026-12-30T07:00:00Z", "2026-12-31T07:00:00Z", "2027-01-01T07:00:00Z", "2027-01-04T07:00:00Z"];
    expect(runs.map((at, i) => runLabel(at, "Europe/London", "weekdays", runs[i - 1]))).toEqual(["Wed 30 Dec", "Thu 31", "Fri 1 Jan", "Mon 4"]);
    expect(runLabel("2027-01-01T03:00:00Z", "America/Chicago", "daily", "2026-12-31T03:00:00Z")).toBe("Thu 31");
  });
});

it("says when a job starts at once", () => {
  expect(sentenceText(nowSentence({ who: "Fern", title: "", formats: ["pdf"] }))).toBe("Fern starts this job now and leaves a PDF in your Inbox.");
  expect(sentenceText(nowSentence({ title: "Prices", formats: [] }))).toBe("The best-suited hob starts “Prices” now and leaves a note in your Inbox.");
});
