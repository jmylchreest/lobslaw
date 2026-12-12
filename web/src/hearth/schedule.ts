import type { Cadence, JobInput, Routine, ScheduleRequest } from "./model";
import { hobStarters } from "./hobStarters";
import { browserTimeZone, FALLBACK_TIMEZONE, isTimeZone } from "./timezone";

/** The timing half of the schedule builder. zone is always a valid IANA zone. */
export interface ScheduleTimingForm { cadence: Cadence; time: string; date: string; days: number[]; zone: string }

// Sunday is 0, as Go's time.Weekday and the server's days field count; the builder lists Monday first.
export const weekdays = [
  { day: 1, short: "Mon", name: "Monday" }, { day: 2, short: "Tue", name: "Tuesday" }, { day: 3, short: "Wed", name: "Wednesday" },
  { day: 4, short: "Thu", name: "Thursday" }, { day: 5, short: "Fri", name: "Friday" }, { day: 6, short: "Sat", name: "Saturday" },
  { day: 0, short: "Sun", name: "Sunday" },
] as const;

/** The cadences the builder offers, in order. quick is the sample workshop's 30-second test. */
export const cadenceOptions: readonly { value: Cadence; label: string; sampleOnly?: true }[] = [
  { value: "once", label: "Once" }, { value: "daily", label: "Daily" }, { value: "weekdays", label: "Weekdays" },
  { value: "weekly", label: "Weekly" }, { value: "custom", label: "Custom" },
  { value: "quick", label: "Every 30 seconds · test", sampleOnly: true },
];

/** File formats a schedule can attach; none means a note in the Inbox. */
export const deliveryFormats = [{ value: "pdf", label: "PDF" }, { value: "csv", label: "CSV" }, { value: "md", label: "Markdown" }] as const;

const dailyBrief = hobStarters.find(starter => starter.name === "Daily Brief")!;
/** Ready-made jobs offered as chips above the job field; cadence is the default an empty-page example starts with. */
export const scheduleSuggestions: readonly { title: string; outcome: string; cadence: Cadence }[] = [
  { title: "Morning brief", outcome: dailyBrief.first, cadence: "daily" },
  { title: "Support queue digest", outcome: "Summarise the support queue: what came in, what is stuck and what needs a reply today.", cadence: "daily" },
  { title: "Weekly GitHub summary", outcome: "Summarise this week's pull requests and issues: what merged, what is waiting for review and anything blocked.", cadence: "weekly" },
];

/** The zone a new schedule starts in: the workspace's saved zone when it is valid, otherwise the browser's. Never "". */
export const scheduleZone = (saved: string | undefined) => isTimeZone(saved) ? saved : browserTimeZone();

const DAY_MS = 24 * 60 * 60 * 1000;
/** How far ahead a one-off date may be. The server allows 366 days from now, so a year of calendar dates always fits. */
export const ONCE_MAX_DAYS = 365;

/** The calendar date in zone, days from now, as YYYY-MM-DD. */
export function zoneDate(zone: string, days = 0, now = Date.now()) {
  return new Intl.DateTimeFormat("en-CA", { timeZone: zone, year: "numeric", month: "2-digit", day: "2-digit" }).format(now + days * DAY_MS);
}

/** The zones the picker offers, always including current so the select can show it. */
export function zoneOptions(current: string, supported: () => string[] = () => Intl.supportedValuesOf("timeZone")) {
  let zones: string[];
  try {
    zones = supported().filter(isTimeZone);
  } catch {
    zones = [];
  }
  return [...new Set([current, "UTC", ...zones])].sort((a, b) => a.localeCompare(b));
}

/** The body for schedules and preview-schedule. Date and days go only with the cadence that uses them. */
export function scheduleRequest(job: JobInput, form: ScheduleTimingForm): ScheduleRequest {
  const base = { ...job, time: form.time, timezone: form.zone };
  switch (form.cadence) {
    case "once": return { ...base, cadence: "once", date: form.date };
    case "custom": return { ...base, cadence: "custom", days: [...form.days].sort((a, b) => a - b) };
    default: return { ...base, cadence: form.cadence };
  }
}

/** What still stops the timing being complete, or "" when it is. */
export function timingProblem(form: ScheduleTimingForm) {
  if (form.cadence === "once" && !form.date) return "Choose a date.";
  if (form.cadence === "custom" && !form.days.length) return "Choose at least one day.";
  if (form.cadence !== "quick" && !/^\d{2}:\d{2}$/.test(form.time)) return "Choose a time.";
  return "";
}

const list = (items: readonly string[]) => items.length < 2 ? items.join("") : `${items.slice(0, -1).join(", ")} and ${items.at(-1)}`;

function longDate(date: string) {
  const [year, month, day] = date.split("-").map(Number);
  // A calendar date, read in UTC so the browser's own zone cannot move it to a neighbouring day.
  const at = new Date(Date.UTC(year, month - 1, day));
  return `${weekdays.find(w => w.day === at.getUTCDay())!.name} ${day} ${at.toLocaleDateString("en-GB", { month: "long", timeZone: "UTC" })} ${year}`;
}

/** When it runs, in words, without the zone. */
export function cadencePhrase(form: Pick<ScheduleTimingForm, "cadence" | "time" | "date" | "days">) {
  const at = `at ${form.time}`;
  switch (form.cadence) {
    case "quick": return "every 30 seconds, as a test";
    case "once": return `once, on ${form.date ? longDate(form.date) : "a date you choose"}, ${at}`;
    case "daily": return `every day ${at}`;
    case "weekdays": return `every weekday ${at}`;
    case "weekly": return `every Monday ${at}`;
    case "custom": {
      const days = weekdays.filter(w => form.days.includes(w.day)).map(w => `${w.name}s`);
      return `on ${days.length ? list(days) : "the days you choose"} ${at}`;
    }
  }
}

/** What lands in the Inbox: a note, or the chosen files. */
export function deliveryPhrase(formats: readonly string[]) {
  const names = deliveryFormats.filter(f => formats.includes(f.value)).map(f => f.label);
  if (!names.length) return "a note in your Inbox";
  if (names.length > 1) return `${list(names)} files in your Inbox`;
  return names[0] === "Markdown" ? "a Markdown file in your Inbox" : `a ${names[0]} in your Inbox`;
}

export type SentencePart = { text: string; strong?: boolean };

/** The Summary's plain-English sentence. It always names the zone the server will read the times in. */
export function scheduleSentence({ who, title, form, formats }: { who?: string; title: string; form: ScheduleTimingForm; formats: readonly string[] }): SentencePart[] {
  return [
    ...(who ? [{ text: who, strong: true }] : [{ text: "The best-suited hob" }]),
    { text: title ? ` runs “${title}” ` : " runs this job " },
    { text: cadencePhrase(form), strong: true },
    { text: form.cadence === "quick" ? ` (times in ${form.zone})` : ` ${form.zone} time` },
    { text: " and leaves " },
    { text: deliveryPhrase(formats), strong: true },
    { text: "." },
  ];
}
export const sentenceText = (parts: readonly SentencePart[]) => parts.map(part => part.text).join("");

function shortDate(date: string) {
  const [year, month, day] = date.split("-").map(Number);
  const at = new Date(Date.UTC(year, month - 1, day));
  return `${weekdays.find(w => w.day === at.getUTCDay())!.short} ${day} ${at.toLocaleDateString("en-GB", { month: "short", timeZone: "UTC" })}`;
}

function routineWhen(routine: Pick<Routine, "cadence" | "time" | "date" | "days">) {
  switch (routine.cadence) {
    case "quick": return "Every 30 seconds";
    case "once": return `Once · ${routine.date ? `${shortDate(routine.date)} · ` : ""}${routine.time}`;
    case "weekdays": return `Weekdays · ${routine.time}`;
    case "weekly": return `Mondays · ${routine.time}`;
    case "custom": return `${weekdays.filter(w => routine.days?.includes(w.day)).map(w => w.short).join(", ")} · ${routine.time}`;
    default: return `Every day · ${routine.time}`;
  }
}

/** The Schedules list's When column, naming the schedule's zone (UTC if unset) whenever it differs from the workspace's. */
export function routineFrequency(routine: Pick<Routine, "cadence" | "time" | "date" | "days" | "timezone">, workspaceZone: string) {
  const zone = routine.timezone || FALLBACK_TIMEZONE;
  return routine.cadence === "quick" || zone === workspaceZone ? routineWhen(routine) : `${routineWhen(routine)} · ${zone}`;
}

/** A run instant as the Summary lists it, in the schedule's zone; after a run in the same month, the month is left out. */
export function runLabel(at: string, zone: string, cadence: Cadence, previous?: string) {
  const when = new Date(at);
  if (cadence === "quick") return when.toLocaleTimeString("en-GB", { timeZone: zone, hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" });
  const month = (instant: Date) => instant.toLocaleDateString("en-GB", { timeZone: zone, year: "numeric", month: "short" });
  const sameMonth = previous !== undefined && month(new Date(previous)) === month(when);
  // Every run is at the same wall-clock time in the zone, which the sentence already gives.
  return when.toLocaleDateString("en-GB", { timeZone: zone, weekday: "short", day: "numeric", ...(sameMonth ? {} : { month: "short" }) });
}
