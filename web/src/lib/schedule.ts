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

/** File formats a schedule can attach; none means a note in Files. */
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
  if (Number.isNaN(at.getTime())) return date;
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

/** What lands in Files: a note, or the chosen files. */
export function deliveryPhrase(formats: readonly string[]) {
  const names = deliveryFormats.filter(f => formats.includes(f.value)).map(f => f.label);
  if (!names.length) return "a note in Files";
  if (names.length > 1) return `${list(names)} files in Files`;
  return names[0] === "Markdown" ? "a Markdown file in Files" : `a ${names[0]} in Files`;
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
/** The same for a job that starts at once. */
export function nowSentence({ who, title, formats }: { who?: string; title: string; formats: readonly string[] }): SentencePart[] {
  return [
    ...(who ? [{ text: who, strong: true }] : [{ text: "The best-suited hob" }]),
    { text: title ? ` starts “${title}” ` : " starts this job " },
    { text: "now", strong: true },
    { text: " and leaves " },
    { text: deliveryPhrase(formats), strong: true },
    { text: "." },
  ];
}
export const sentenceText = (parts: readonly SentencePart[]) => parts.map(part => part.text).join("");

// The server takes a one-digit hour, such as 9:00.
export const clockTime = (time: string) => time && time.padStart(5, "0");

/** Names the zone (UTC if unset) when it differs from the workspace's. */
export function routineFrequency(routine: Pick<Routine, "cadence" | "time" | "date" | "days" | "timezone">, workspaceZone: string) {
  const zone = routine.timezone || FALLBACK_TIMEZONE;
  const phrase = cadencePhrase({ cadence: routine.cadence, time: clockTime(routine.time), date: routine.date ?? "", days: routine.days ?? [] }) ?? routine.cadence;
  const when = phrase.charAt(0).toUpperCase() + phrase.slice(1);
  return routine.cadence === "quick" || zone === workspaceZone ? when : `${when} · ${zone}`;
}

/** A run instant as the Summary lists it, in the schedule's zone; after a run in the same month, the month is left out. */
export function runLabel(at: string, zone: string, cadence: Cadence, previous?: string) {
  const when = new Date(at);
  if (cadence === "quick") return when.toLocaleTimeString([], { timeZone: zone, hour: "numeric", minute: "2-digit", second: "2-digit" });
  const month = (instant: Date) => instant.toLocaleDateString("en-GB", { timeZone: zone, year: "numeric", month: "short" });
  const sameMonth = previous !== undefined && month(new Date(previous)) === month(when);
  // Every run is at the same wall-clock time in the zone, which the sentence already gives.
  return when.toLocaleDateString("en-GB", { timeZone: zone, weekday: "short", day: "numeric", ...(sameMonth ? {} : { month: "short" }) });
}

export interface WeekRun { id: string; day: string; time: string; at: number; paused: boolean }
export interface WeekDay { date: string; runs: WeekRun[] }
type WeekRoutine = Pick<Routine, "id" | "cadence" | "time" | "date" | "days" | "timezone" | "next" | "paused" | "completed">;

const addDays = (date: string, days: number) => new Date(Date.parse(`${date}T00:00:00Z`) + days * DAY_MS).toISOString().slice(0, 10);

// One formatter per zone; undefined where the browser can't read it.
const clocks = new Map<string, Intl.DateTimeFormat | undefined>();

function clockIn(zone: string) {
  if (!clocks.has(zone)) {
    let clock: Intl.DateTimeFormat | undefined;
    try {
      clock = new Intl.DateTimeFormat("en-CA", { timeZone: zone, year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
    } catch { /* The server knows zones some browsers don't. */ }
    clocks.set(zone, clock);
  }
  return clocks.get(zone);
}

/** The clock in zone at an instant, as YYYY-MM-DD and HH:MM. */
function wallClock(at: number, zone: string) {
  const parts = Object.fromEntries(clockIn(zone)!.formatToParts(at).map(part => [part.type, part.value]));
  return { date: `${parts.year}-${parts.month}-${parts.day}`, time: `${parts.hour}:${parts.minute}` };
}

const wallTime = (date: string, time: string) => Date.parse(`${date}T${clockTime(time)}:00Z`);

/** Picks the instant as Go would; undefined if none. */
export function zoneInstant(date: string, time: string, zone: string) {
  const wall = wallTime(date, time);
  if (Number.isNaN(wall) || !clockIn(zone)) return undefined;
  const offset = (at: number) => {
    const clock = wallClock(at, zone);
    return wallTime(clock.date, clock.time) - at;
  };
  const at = wall - offset(wall - offset(wall));
  const found = wallClock(at, zone);
  return found.date === date && found.time === clockTime(time) ? at : undefined;
}

/** Whether only the server's next run can be shown. */
export function nextRunOnly(routine: Pick<Routine, "cadence" | "time" | "timezone">) {
  return routine.cadence !== "quick" && (!clockIn(routine.timezone || FALLBACK_TIMEZONE) || Number.isNaN(wallTime("2000-01-01", routine.time)));
}

// A zero time from the server means not finished.
export const isFinished = (routine: Pick<Routine, "completed">) => !!routine.completed && !routine.completed.startsWith("0001");

function runsOnDate(routine: WeekRoutine, date: string) {
  const day = new Date(`${date}T00:00:00Z`).getUTCDay();
  switch (routine.cadence) {
    case "once": return date === routine.date;
    case "weekdays": return day > 0 && day < 6;
    case "weekly": return day === 1;
    case "custom": return !!routine.days?.includes(day);
    default: return true;
  }
}

/** Runs to come in seven workspace days; others give only their next. */
export function weekAhead(routines: readonly WeekRoutine[], zone: string, now: number, others: readonly { id: string; next: string }[] = []): WeekDay[] {
  const today = wallClock(now, zone).date;
  const days: WeekDay[] = Array.from({ length: 7 }, (_, i) => ({ date: addDays(today, i), runs: [] }));
  function add(id: string, at: number, paused: boolean) {
    const clock = wallClock(at, zone);
    days.find(day => day.date === clock.date)?.runs.push({ id, at, day: clock.date, time: clock.time, paused });
  }
  for (const routine of routines) {
    if (isFinished(routine)) continue;
    // A test schedule repeats all day, so each day says so once.
    if (routine.cadence === "quick") {
      for (const day of days) day.runs.push({ id: routine.id, at: 0, day: day.date, time: "", paused: routine.paused });
      continue;
    }
    // The server's next run comes first; a paused one's is stale.
    const next = routine.paused ? NaN : Date.parse(routine.next);
    const first = next > now ? next : now + 1;
    // Two days early and late, as zones can be a day apart.
    for (let i = -2; i < 9; i++) {
      const date = addDays(today, i);
      if (!runsOnDate(routine, date)) continue;
      const at = zoneInstant(date, routine.time, routine.timezone || FALLBACK_TIMEZONE);
      if (at !== undefined && at >= first) add(routine.id, at, routine.paused);
    }
  }
  const unreadable = routines.filter(r => !r.paused && !isFinished(r) && nextRunOnly(r));
  for (const other of [...others, ...unreadable]) {
    const at = Date.parse(other.next);
    if (at > now) add(other.id, at, false);
  }
  for (const day of days) day.runs.sort((a, b) => a.at - b.at || a.id.localeCompare(b.id));
  return days;
}

/** How often, without the time. */
export function cadenceShort(routine: Pick<Routine, "cadence" | "days">) {
  switch (routine.cadence) {
    case "quick": return "Every 30 seconds";
    case "once": return "Once";
    case "weekdays": return "Weekdays";
    case "weekly": return "Mondays";
    case "custom": return weekdays.filter(w => routine.days?.includes(w.day)).map(w => w.short).join(", ");
    default: return "Every day";
  }
}

/** Rows as they were just pressed, until the server answers. */
export function asPressed<T extends { id: string; paused: boolean }>(section: string, rows: readonly T[], sending: ReadonlyMap<string, string>): T[] {
  return rows.map(row => {
    const action = sending.get(`${section}/${row.id}`);
    return action === "pause" || action === "resume" ? { ...row, paused: action === "pause" } : row;
  });
}

const monthNames = ["", "January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"];
const dayName = (value: string) => weekdays.find(day => String(day.day) === value || day.day === 0 && value === "7" || day.name.slice(0, 3).toUpperCase() === value.toUpperCase())?.name ?? value;
const monthName = (value: string) => monthNames[Number(value)] || monthNames.find(name => name.slice(0, 3).toUpperCase() === value.toUpperCase()) || value;
const fieldWords = (field: string, name: (value: string) => string = value => value): string => list(field.split(",").map(part => {
  const [range, step] = part.split("/");
  const words = range === "*" ? "every" : range.split("-").map(name).join(" to ");
  return step ? range === "*" ? `every ${step}` : `${words}, every ${step}` : words;
}));

/** Render calendar fields and intervals in words, including less common repeating patterns. */
export function cronDescription(schedule: string) {
  const [prefix, ...rest] = schedule.trim().split(/\s+/);
  const zone = /^(CRON_TZ|TZ)=/.test(prefix) ? prefix.split("=")[1] : "";
  const expression = zone ? rest.join(" ") : schedule.trim();
  const [minute, hour, day, month, week] = expression.split(/\s+/);
  const descriptors: Record<string, string> = { "@yearly": "Every year on 1 January at 00:00", "@annually": "Every year on 1 January at 00:00", "@monthly": "Every month on day 1 at 00:00", "@weekly": "Every Sunday at 00:00", "@daily": "Every day at 00:00", "@midnight": "Every day at 00:00", "@hourly": "Every hour" };
  let words = descriptors[expression] ?? (expression.startsWith("@every ") ? `Every ${expression.slice(7).replace(/(\d+)(h|m|s)/g, (_, number: string, unit: string) => `${number} ${{ h: "hours", m: "minutes", s: "seconds" }[unit]} `).trim()}` : "Timing unavailable");
  if (/^\d+$/.test(minute) && /^\d+$/.test(hour) && day === "*" && month === "*") {
    const at = `${hour.padStart(2, "0")}:${minute.padStart(2, "0")}`;
    words = week === "*" ? `Every day at ${at}` : week === "1-5" ? `Every weekday at ${at}` : `Every ${fieldWords(week, dayName)} at ${at}`;
  } else if (/^\*\/\d+$/.test(minute) && hour === "*" && day === "*" && month === "*" && week === "*") {
    words = `Every ${minute.slice(2)} minutes`;
  } else if (expression.split(/\s+/).length === 5) {
    const parts = [minute === "*" ? "Every minute" : `At minute ${fieldWords(minute)}`];
    if (hour !== "*") parts.push(`during hour ${fieldWords(hour)}`);
    if (day !== "*") parts.push(`on day ${fieldWords(day)} of the month`);
    if (month !== "*") parts.push(`in ${fieldWords(month, monthName)}`);
    if (week !== "*") parts.push(`${day === "*" ? "on" : "or on"} ${fieldWords(week, dayName)}`);
    words = parts.join(", ");
  }
  return `${words}${zone ? ` · ${zone}` : ""}`;
}
