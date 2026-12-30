import type { InboxItem, TaskApproval } from "../api";
import type { DailyAgenda, Snapshot } from "../hearth/model";
import { jobProgress, jobStepTitle, liveJobsForRoom } from "../hearth/liveJobs";
import { groupDeliveries, isActiveJob } from "../hearth/presentation";
import { progressForWork, progressView, serverNow } from "../hearth/progress";

/** Operators connect Google Calendar on the node; Home links to their guide. */
export const CALENDAR_GUIDE = "https://github.com/jmylchreest/lobslaw/blob/main/docs/user/features/google-calendar.md";

const DAY = 24 * 60 * 60 * 1000;
const HOUR = 60 * 60 * 1000;
const SHOWN_ROWS = 5;
const SHOWN_NEW = 3;

export function recentDeliveries(state: Snapshot, team: string | undefined, now: number) {
  return groupDeliveries((state.deliveries ?? []).filter(d => (!team || d.team === team) && !d.archived))
    .filter(({ latest }) => {
      const at = Date.parse(latest.date);
      return at <= now && at >= now - DAY;
    });
}

/** Unread work first; with none, what arrived in the last day. */
export function newForYou(state: Snapshot, team: string | undefined, now: number) {
  const unread = groupDeliveries((state.deliveries ?? []).filter(d => (!team || d.team === team) && !d.archived))
    .filter(group => group.versions.some(d => !d.read));
  const shown = unread.length ? unread : recentDeliveries(state, team, now);
  return {
    title: unread.length || !shown.length ? "New for you" : "Delivered today",
    unread: unread.length > 0,
    items: shown.slice(0, SHOWN_NEW).map(({ latest, label }) => ({ key: latest.id, label, to: `/inbox/${encodeURIComponent(latest.id)}` })),
  };
}

export function comingUp(state: Snapshot, team: string | undefined) {
  return (state.schedules ?? [])
    .filter(schedule => !schedule.paused && (!team || schedule.team === team) && !schedule.next.startsWith("0001") && Number.isFinite(Date.parse(schedule.next)))
    .sort((a, b) => Date.parse(a.next) - Date.parse(b.next));
}

/** A job in flight: a workshop job, or work the lead handed out from chat. */
export interface UnderwayJob { id: string; bot: string; title: string; to: string; step?: string; percent?: number }

/** What is running now, without what waits on the reader. */
export function underway(state: Snapshot, team: string | undefined, lead: string, bots: readonly string[], activity: readonly InboxItem[], approvals: readonly TaskApproval[]): UnderwayJob[] {
  const now = serverNow(state);
  const percent = (work: Parameters<typeof progressForWork>[1]) => {
    const entry = progressForWork(state.progress, work);
    return entry && progressView(entry, now).percent;
  };
  const jobs = (state.jobs ?? []).filter(job => (!team || job.team === team) && isActiveJob(job))
    .map(job => ({ id: job.id, bot: job.bot, title: job.title, to: `/jobs/${encodeURIComponent(job.id)}`, percent: percent({ job: job.id }) }));
  const handedOut = liveJobsForRoom(lead, bots, [], activity, approvals).jobs.flatMap(job => {
    const progress = jobProgress(job.steps);
    if (progress.over || progress.needs) return [];
    const current = job.steps.find(step => step.status !== "done") ?? job.steps[0];
    const tasks = job.steps.flatMap(step => step.item.task_id ? [step.item.task_id] : []);
    return [{ id: job.id, bot: current.item.recipient, title: jobStepTitle(current), to: `/bots/${encodeURIComponent(lead)}`, step: progress.label, percent: percent({ turn: job.id, tasks }) }];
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

/** A run's time, with its weekday when it is not today. */
export function runTime(next: string, now: number, zone: string) {
  if (agendaDay(Date.parse(next), zone) === agendaDay(now, zone)) return timeIn(next, zone);
  return `${new Date(next).toLocaleDateString([], { weekday: "short", timeZone: zone })} ${timeIn(next, zone)}`;
}

/** Calendar events and scheduled runs in time order, titled for what they cover. */
export function laterRows(state: Snapshot, team: string | undefined, agenda: DailyAgenda | undefined, now: number, zone: string) {
  const today = agendaDay(now, zone);
  const events = (agenda?.events ?? []).map((event, index) => ({
    order: event.allDay ? 0 : Date.parse(event.start),
    earlier: !event.allDay && Date.parse(event.start) < now - HOUR,
    today: true,
    row: {
      key: `event-${event.start}-${index}`, at: event.start,
      time: event.allDay ? "All day" : timeIn(event.start, agenda?.timezone || zone),
      label: event.title || "Untitled event", ...(event.link && { href: event.link }),
    } as DayRow,
  }));
  const runs = comingUp(state, team).map(run => {
    const sameDay = agendaDay(Date.parse(run.next), zone) === today;
    return {
      order: Date.parse(run.next), earlier: false, today: sameDay,
      row: {
        key: `run-${run.id}`, at: run.next, label: run.title, to: "/schedules", time: runTime(run.next, now, zone),
      } as DayRow,
    };
  });
  // What is still to come is listed before what has been.
  const all = [...events, ...runs].sort((a, b) => Number(a.earlier) - Number(b.earlier) || a.order - b.order);
  const shown = all.slice(0, SHOWN_ROWS).sort((a, b) => a.order - b.order);
  return {
    title: shown.some(item => !item.today) ? "Coming up" : shown.some(item => item.earlier) ? "Today" : "Later today",
    rows: shown.map(item => item.row),
    moreEvents: events.some(event => !shown.includes(event)),
    runsToday: runs.filter(run => run.today).length,
  };
}
