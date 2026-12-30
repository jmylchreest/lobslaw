import type { InboxItem, TaskApproval } from "../api";
import type { DailyAgenda, Delivery, Job, Snapshot } from "../hearth/model";
import { jobProgress, jobStepTitle, liveJobsForRoom } from "../hearth/liveJobs";
import { awaitsReader, chatPath, isActiveJob } from "../hearth/presentation";
import { progressForWork, progressView, serverNow } from "../hearth/progress";
import { runWhen } from "./when";

/** Operators connect Google Calendar on the node; Home links to their guide. */
export const CALENDAR_GUIDE = "https://github.com/jmylchreest/lobslaw/blob/main/docs/user/features/google-calendar.md";

const DAY = 24 * 60 * 60 * 1000;
const HOUR = 60 * 60 * 1000;
const SHOWN_ROWS = 5;
const SHOWN_NEW = 3;

/** Each report's versions together, newest first; every note on its own. */
function byReport(deliveries: readonly Delivery[]) {
  const reports = new Map<string, Delivery[]>();
  for (const delivery of [...deliveries].sort((a, b) => Date.parse(b.date) - Date.parse(a.date))) {
    const key = delivery.artifact ? `report:${delivery.artifact}` : delivery.id;
    reports.set(key, [...reports.get(key) ?? [], delivery]);
  }
  return [...reports.values()];
}

/** Unread work first; with none, what arrived in the last day. */
export function newForYou(state: Snapshot, team: string | undefined, now: number) {
  const all = byReport((state.deliveries ?? []).filter(d => (!team || d.team === team) && !d.archived));
  const unread = all.filter(versions => versions.some(d => !d.read));
  const shown = unread.length ? unread : all.filter(([latest]) => Date.parse(latest.date) <= now && Date.parse(latest.date) >= now - DAY);
  return {
    title: unread.length || !shown.length ? "New for you" : "Delivered today",
    unread: unread.length > 0,
    items: shown.slice(0, SHOWN_NEW).map(versions => ({
      key: versions[0].id,
      label: versions[0].title + (versions.length > 1 ? ` · ${versions.length} versions` : ""),
      to: `/inbox/${encodeURIComponent(versions[0].id)}`,
    })),
  };
}

export function comingUp(state: Snapshot, team: string | undefined) {
  return (state.schedules ?? [])
    .filter(schedule => !schedule.paused && (!schedule.completed || schedule.completed.startsWith("0001")) && (!team || schedule.team === team) && !schedule.next.startsWith("0001") && Number.isFinite(Date.parse(schedule.next)))
    .sort((a, b) => Date.parse(a.next) - Date.parse(b.next));
}

/** A job in flight: a workshop job, or work the lead handed out from chat. */
export interface UnderwayJob { id: string; bot: string; title: string; to: string; step?: string; percent?: number }

const resumed = new Set<TaskApproval["state"]>(["TASK_APPROVAL_STATE_READY", "TASK_APPROVAL_STATE_RUNNING", "TASK_APPROVAL_STATE_RESUMING"]);

/** What is running now, without what waits on the reader. */
export function underway(state: Snapshot, team: string | undefined, lead: string, bots: readonly string[], activity: readonly InboxItem[], approvals: readonly TaskApproval[]): UnderwayJob[] {
  const now = serverNow(state);
  const percent = (work: Parameters<typeof progressForWork>[1]) => {
    const entry = progressForWork(state.progress, work);
    return entry && progressView(entry, now).percent;
  };
  const task = (job: Job) => approvals.find(approval => approval.id === job.task);
  // A decided job may not have caught up with its task yet.
  const inFlight = (job: Job) => {
    const approval = task(job);
    if (approval && awaitsReader(approval)) return false;
    return isActiveJob(job) || (job.state === "waiting" && !!approval && resumed.has(approval.state));
  };
  const jobs = (state.jobs ?? []).filter(job => (!team || job.team === team) && inFlight(job))
    .map(job => ({ id: job.id, bot: job.bot, title: job.title, to: `/jobs/${encodeURIComponent(job.id)}`, percent: percent({ job: job.id }) }));
  const handedOut = liveJobsForRoom(lead, bots, [], activity, approvals).jobs.flatMap(job => {
    const progress = jobProgress(job.steps);
    if (progress.over || progress.needs) return [];
    const current = job.steps.find(step => step.status !== "done") ?? job.steps[0];
    const tasks = job.steps.flatMap(step => step.item.task_id ? [step.item.task_id] : []);
    return [{ id: job.id, bot: current.item.recipient, title: jobStepTitle(current), to: chatPath(lead), step: progress.label, percent: percent({ turn: job.id, tasks }) }];
  });
  return [...jobs, ...handedOut];
}

export interface DayRow { key: string; at: string; time: string; label: string; to?: string; href?: string }

/** The day in a named zone, as YYYY-MM-DD. */
export function agendaDay(now: number, zone?: string) {
  try { return new Intl.DateTimeFormat("en-CA", { timeZone: zone, dateStyle: "short" }).format(now); }
  catch { return new Date(now).toISOString().slice(0, 10); }
}

function timeIn(value: string, zone?: string) {
  const options = { hour: "2-digit", minute: "2-digit", hourCycle: "h23" } as const;
  try { return new Date(value).toLocaleTimeString([], { timeZone: zone, ...options }); }
  catch { return new Date(value).toLocaleTimeString([], options); }
}

function weekday(value: string, zone?: string) {
  try { return new Date(value).toLocaleDateString([], { weekday: "short", timeZone: zone }); }
  catch { return new Date(value).toLocaleDateString([], { weekday: "short" }); }
}

/** The hour of the day in a named zone, 0 to 23. */
export function hourIn(now: number, zone: string) {
  try { return Number(new Intl.DateTimeFormat("en-GB", { timeZone: zone, hour: "2-digit", hourCycle: "h23" }).format(now)); }
  catch { return new Date(now).getHours(); }
}

/** Calendar events and scheduled runs in time order, titled for what they cover. */
export function laterRows(state: Snapshot, team: string | undefined, agenda: DailyAgenda | undefined, now: number, zone: string) {
  const today = agendaDay(now, zone);
  const starts = (agenda?.events ?? []).map(event => event.allDay ? 0 : Date.parse(event.start));
  // Events carry no end, so the last to start may still be on.
  const latest = Math.max(0, ...starts.filter(at => at <= now));
  const events = (agenda?.events ?? []).map((event, index) => {
    const at = starts[index], shownIn = agenda?.timezone || zone;
    const time = event.allDay ? "All day"
      : agendaDay(at, shownIn) === agendaDay(now, shownIn) ? timeIn(event.start, shownIn) : `${weekday(event.start, shownIn)} ${timeIn(event.start, shownIn)}`;
    return {
      order: at, past: !event.allDay && at < latest, started: !event.allDay && at <= now, ahead: !event.allDay && at > now - HOUR, today: true,
      row: { key: `event-${event.start}-${index}`, at: event.start, time, label: event.title || "Untitled event", ...(event.link && { href: event.link }) } as DayRow,
    };
  });
  const runs = comingUp(state, team).map(run => {
    const sameDay = agendaDay(Date.parse(run.next), zone) === today;
    return {
      order: Date.parse(run.next), past: false, started: false, ahead: sameDay, today: sameDay,
      row: { key: `run-${run.id}`, at: run.next, label: run.title, to: "/schedules", time: runWhen(Date.parse(run.next), now, zone) } as DayRow,
    };
  });
  // What may still matter is kept before what has been overtaken.
  const all = [...events, ...runs].sort((a, b) => Number(a.past) - Number(b.past) || a.order - b.order);
  const shown = all.slice(0, SHOWN_ROWS).sort((a, b) => a.order - b.order);
  return {
    title: shown.some(item => !item.today) ? "Coming up" : shown.some(item => item.started) ? "Today" : "Later today",
    rows: shown.map(item => item.row),
    moreEvents: events.some(event => !shown.includes(event)),
    /** Events and runs still ahead today. */
    due: [...events, ...runs].filter(item => item.ahead).length,
  };
}
