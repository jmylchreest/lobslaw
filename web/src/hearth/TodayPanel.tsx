import { useEffect, useId, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { Link } from "react-router-dom";
import type { Bot, InboxItem, TaskApproval } from "../api";
import { useLoad } from "../components/ui";
import { messageClock } from "../routes/BotRoom";
import { FALLBACK_TIMEZONE } from "./timezone";
import { hearthApi, type AgendaReason, type DailyAgenda as Agenda, type Snapshot } from "./model";
import { Icon } from "./Icon";
import { HobPortrait } from "./HobPortrait";
import { botName, groupDeliveries, isActiveJob, requestCopy } from "./presentation";
import { jobProgress, jobStepTitle, liveJobsForRoom } from "./liveJobs";
import { RequestActions } from "./ApprovalDrawer";
import { ProgressBar } from "./HobProgress";
import { progressForWork, progressView, serverNow } from "./progress";
import { loadCatchUp, mergeBriefing, summarizeCatchUp, type BriefingData, type BriefingPrompt, type BriefingSource } from "./catchUp";

/** Matches today.css: from this width the panel is a column beside the chat; below it, a sheet. */
export const TODAY_COLUMN = "(min-width: 1280px)";
/** Operators connect Google Calendar on the node; the panel links to their guide. */
export const CALENDAR_GUIDE = "https://github.com/jmylchreest/lobslaw/blob/main/docs/docs/features/google-calendar.md";
/** Reasons that mean there is no calendar to read yet, rather than one that failed. */
const unconnected = new Set<AgendaReason | undefined>(["not_configured", "no_calendars"]);
const deliveredWindow = 24 * 60 * 60 * 1000;
const clockTick = 15_000;
const shownNeeds = 3;
const shownDeliveries = 3;
const shownRuns = 3;
const shownUnderway = 4;
const shownEvents = 5;
const sourceNames: Record<BriefingSource, string> = { workspace: "Workspace jobs and deliveries", approvals: "Task approvals", activity: "Recent agent activity" };


function storageKey(user: string, team?: string) {
  return `hob-daily-brief:${JSON.stringify([user, team ?? ""])}`;
}

/** Whether this browser shows the Today panel. The key predates the panel, so a brief hidden before stays hidden. */
export function useTodayPanelVisibility(user: string, team?: string) {
  const key = storageKey(user, team);
  const [override, setOverride] = useState<{ key: string; hidden: boolean }>();
  const stored = useMemo(() => {
    try { return localStorage.getItem(key) === "hidden"; }
    catch { return false; }
  }, [key]);
  const hidden = override?.key === key ? override.hidden : stored;
  const setVisible = (visible: boolean) => {
    setOverride({ key, hidden: !visible });
    try {
      if (visible) localStorage.removeItem(key);
      else localStorage.setItem(key, "hidden");
    } catch { /* keep the preference for the current session */ }
  };
  return [!hidden, setVisible] as const;
}

function watchColumn(change: () => void) {
  const query = window.matchMedia(TODAY_COLUMN);
  query.addEventListener("change", change);
  return () => query.removeEventListener("change", change);
}

/** Whether the panel fits beside the chat. Server rendering assumes it does. */
export function useTodayColumn() {
  return useSyncExternalStore(watchColumn, () => window.matchMedia(TODAY_COLUMN).matches, () => true);
}

export function recentDeliveries(state: Snapshot, team: string | undefined, now: number) {
  const belongs = (record: { team: string }) => !team || record.team === team;
  return groupDeliveries((state.deliveries ?? []).filter(delivery => belongs(delivery) && !delivery.archived))
    .filter(({ latest }) => {
      const at = Date.parse(latest.date);
      return at <= now && at >= now - deliveredWindow;
    });
}

export function comingUp(state: Snapshot, team: string | undefined) {
  return (state.schedules ?? [])
    .filter(schedule => !schedule.paused && (!team || schedule.team === team) && !schedule.next.startsWith("0001") && Number.isFinite(Date.parse(schedule.next)))
    .sort((a, b) => Date.parse(a.next) - Date.parse(b.next));
}

/** A job in flight: a workshop job, or work the lead handed out from chat, which names its current step as the job card does; percent is the hob's latest fresh report. */
export interface UnderwayJob { id: string; bot: string; title: string; to: string; step?: string; percent?: number }

/** What is running now, without what waits on the reader, which Needs you already shows. */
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
    return [{ id: job.id, bot: current.item.recipient, title: jobStepTitle(current), to: "/", step: progress.label, percent: percent({ turn: job.id, tasks }) }];
  });
  return [...jobs, ...handedOut];
}

function runLabel(at: number, now: number) {
  return new Date(at).toDateString() === new Date(now).toDateString() ? messageClock(at) : `${new Date(at).toLocaleDateString([], { weekday: "short" })} ${messageClock(at)}`;
}
function since(at: number, now: number) {
  const minutes = Math.max(0, Math.floor((now - at) / 60_000));
  if (minutes < 1) return "now";
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  return hours < 24 ? `${hours}h` : `${Math.floor(hours / 24)}d`;
}
function agendaDay(now: number, zone: string) {
  try { return new Intl.DateTimeFormat("en-CA", { timeZone: zone, dateStyle: "short" }).format(now); }
  catch { return new Date(now).toISOString().slice(0, 10); }
}

interface Props {
  state: Snapshot;
  bots: Bot[];
  team?: string;
  /** Every task record the page has polled; the panel keeps the ones from this workshop's hobs. */
  approvals: TaskApproval[];
  activity: InboxItem[];
  prompts: BriefingPrompt[];
  /** The lead hob's id, whose handed-out work counts as underway. */
  lead: string;
  /** Bumped by "Catch me up": re-reads every source in full. */
  refresh: number;
  /** Given in the sheet, which has no chat header beside it, so the panel carries its own "Catch me up". */
  onRefresh?: () => void;
  headingId?: string;
}

export function TodayPanel({ state, bots, team, approvals, activity, prompts, lead, refresh, onRefresh, headingId }: Props) {
  const ownHeading = useId();
  const heading = headingId ?? ownHeading;
  const zone = state.prefs.timezone || FALLBACK_TIMEZONE;
  // Each snapshot poll renders the panel; the tick keeps ages and the agenda day moving between polls.
  const [, setTicks] = useState(0);
  const now = Date.now();
  useEffect(() => {
    const tick = () => setTicks(count => count + 1);
    const interval = setInterval(tick, clockTick);
    document.addEventListener("visibilitychange", tick);
    return () => {
      clearInterval(interval);
      document.removeEventListener("visibilitychange", tick);
    };
  }, []);

  const [checked, setChecked] = useState<{ refresh: number; data: BriefingData }>();
  const checking = checked?.refresh !== refresh;
  useEffect(() => {
    const controller = new AbortController();
    void loadCatchUp(controller.signal).then(data => {
      if (!controller.signal.aborted) setChecked({ refresh, data });
    });
    return () => controller.abort();
  }, [refresh]);

  const day = agendaDay(now, zone);
  const calendar = useLoad(
    async () => ({ day, zone, agenda: await hearthApi.get<Agenda>(`daily-agenda?timezone=${encodeURIComponent(zone)}`) }),
    [zone, day, refresh],
  );
  const agenda = calendar.data?.day === day && calendar.data.zone === zone ? calendar.data.agenda : undefined;

  const live: BriefingData = { workspace: state, approvals, activity, issues: {}, checkedAt: now };
  const merged = mergeBriefing(live, checked?.data);
  const briefing = summarizeCatchUp(merged, bots, team, prompts);
  const issues = Object.entries(checked?.data.issues ?? {}) as [BriefingSource, "unavailable" | "partial"][];
  const delivered = recentDeliveries(state, team, now);
  const runs = comingUp(state, team);
  const running = underway(state, team, lead, bots.map(bot => bot.id), activity, approvals);
  const checkedAt = checked?.data.checkedAt ?? now;

  return (
    <aside className="hb-today" aria-labelledby={heading}>
      <header className="hb-today-head">
        <h2 id={heading} tabIndex={-1}>Today</h2>
        <span role="status">
          {checking ? "Checking the workshop…" : <>
            {new Date(checkedAt).toLocaleDateString([], { weekday: "short", day: "numeric", month: "short" })}
            {" · "}<span className="sr-only">checked at </span>{messageClock(checkedAt)}
          </>}
        </span>
        {onRefresh && <CatchUpButton onClick={onRefresh} busy={checking} />}
      </header>
      {!!issues.length && <ul className="hb-today-issues" aria-label="Catch-up status">
        {issues.map(([source, issue]) => <li key={source}>{sourceNames[source]}: {issue === "partial" ? "only some records loaded." : "unavailable."}</li>)}
      </ul>}
      <NeedsYou items={briefing.needs} bots={bots} now={now} partial={issues.length > 0} state={state} approvals={merged.approvals} />
      <section className="hb-today-card hb-today-underway" aria-labelledby={`${heading}-underway`}>
        <h3 id={`${heading}-underway`} className="hb-eyebrow">Underway</h3>
        {running.length ? <ul className="hb-today-running">
          {running.slice(0, shownUnderway).map(job => {
            const said = [job.step?.toLowerCase(), job.percent !== undefined && `${job.percent}%`].filter(Boolean).join(", ");
            return <li key={job.id}>
              <Link to={job.to} aria-label={said ? `${job.title}, ${said}` : undefined}>
                <HobPortrait bot={job.bot} size={20} />
                <span className="grow">{job.title}</span>
                {/* A known percent replaces the step fraction on screen; the link's name keeps both. */}
                {job.percent !== undefined ? <span className="hb-today-steps">{job.percent}%</span> : job.step && <span className="hb-today-steps">{job.step}</span>}
              </Link>
              {job.percent !== undefined && <ProgressBar percent={job.percent} label={`${job.title} progress`} />}
            </li>;
          })}
        </ul> : <p className="hb-today-empty">Nothing running.</p>}
      </section>
      <section className="hb-today-card hb-today-delivered-card" aria-labelledby={`${heading}-delivered`}>
        <div className="hb-today-eyebrow">
          <h3 id={`${heading}-delivered`} className="hb-eyebrow">Delivered · 24h</h3>
          <Link to="/inbox" aria-label="All deliveries">All</Link>
        </div>
        {delivered.length ? <ul className="hb-today-delivered">
          {delivered.slice(0, shownDeliveries).map(({ latest, versions, label }) => {
            const unread = versions.some(version => !version.read);
            return <li key={latest.id}>
              <Link to={`/inbox/${encodeURIComponent(latest.id)}`} className={unread ? "unread" : undefined}>
                <span className="hb-today-dot" aria-hidden="true" />
                <span className="grow">{label}{unread && <span className="sr-only">, unread</span>}</span>
                <time dateTime={latest.date}>{messageClock(Date.parse(latest.date))}</time>
              </Link>
            </li>;
          })}
        </ul> : <p className="hb-today-empty">Nothing delivered in the last day.</p>}
      </section>
      <section className="hb-today-card" aria-labelledby={`${heading}-calendar`} aria-busy={calendar.loading && !agenda}>
        <h3 id={`${heading}-calendar`} className="hb-eyebrow">Calendar</h3>
        <CalendarBody agenda={agenda} loading={calendar.loading} error={!!calendar.error} retry={() => void calendar.reload()} />
      </section>
      <section className="hb-today-card" aria-labelledby={`${heading}-coming`}>
        <h3 id={`${heading}-coming`} className="hb-eyebrow">Coming up</h3>
        {runs.length ? <ul className="hb-today-runs">
          {runs.slice(0, shownRuns).map(run => <li key={run.id}>
            <time className="hb-today-time" dateTime={run.next}>{runLabel(Date.parse(run.next), now)}</time>
            <Link to="/schedules">{run.title} · {botName(bots, run.bot)}</Link>
          </li>)}
        </ul> : <>
          <p className="hb-today-empty">No schedules yet.</p>
          <Link className="hb-btn ghost sm" to="/schedules/new">New schedule</Link>
        </>}
      </section>
    </aside>
  );
}

export function CatchUpButton({ onClick, busy }: { onClick: () => void; busy?: boolean }) {
  return <button type="button" className="hb-btn hb-head-btn hb-catch-up" aria-busy={busy || undefined} onClick={onClick}>Catch me up</button>;
}

function NeedsYou({ items, bots, now, partial, state, approvals }: {
  items: ReturnType<typeof summarizeCatchUp>["needs"]; bots: Bot[]; now: number; partial: boolean; state: Snapshot; approvals: TaskApproval[];
}) {
  const id = useId();
  const [expanded, setExpanded] = useState(false);
  const shown = expanded ? items : items.slice(0, shownNeeds);
  const extra = items.length - shownNeeds;
  return <section className={`hb-today-card hb-today-needs${items.length ? " has-requests" : ""}`} aria-labelledby={id}>
    <div className="hb-today-eyebrow">
      <h3 id={id} className="hb-eyebrow">Needs you</h3>
      {items.length === 1 ? <span>{since(items[0].at, now)}</span> : items.length > 1 && <span>{items.length}</span>}
    </div>
    {items.length ? <ul>
      {shown.map(item => {
        const name = botName(bots, item.bot);
        const headingId = `${id}-${item.id}`;
        // A hob's chat question is answered in its conversation; everything else is a request with a review.
        if (item.id.startsWith("prompt:")) return <li key={item.id}>
          <div className="hb-today-request">
            <HobPortrait bot={item.bot} size={32} />
            <div className="grow"><strong id={headingId}>{item.title}</strong><small>{name} · {item.status}</small></div>
          </div>
          <Link className="hb-btn primary" to={item.to} aria-describedby={headingId}>Answer</Link>
        </li>;
        const job = state.jobs?.find(candidate => candidate.id === item.job);
        const approval = approvals.find(candidate => candidate.id === item.task);
        const copy = requestCopy({ name, job, approval, demo: state.demo });
        return <li key={item.id}>
          <div className="hb-today-request">
            <HobPortrait bot={item.bot} size={32} />
            <div className="grow"><strong id={headingId}>{copy.heading}</strong><small>{copy.detail}</small></div>
          </div>
          <RequestActions bot={item.bot} name={name} job={job} approval={approval} task={approval?.id} demo={state.demo} describedBy={headingId} fallback={item.to} />
        </li>;
      })}
    </ul> : <p className="hb-today-empty"><Icon name="check" size={14} />{partial ? "Nothing needs you in the records that loaded." : "Nothing needs you."}</p>}
    {extra > 0 && <button type="button" className="hb-text-btn" aria-expanded={expanded} onClick={() => setExpanded(value => !value)}>
      {expanded ? "Show fewer" : `Show ${extra} more`}
    </button>}
  </section>;
}

function CalendarBody({ agenda, loading, error, retry }: { agenda?: Agenda; loading: boolean; error: boolean; retry: () => void }) {
  const failed = (message: string) => <div className="hb-today-error" role="alert">
    <p>{message}</p>
    <button type="button" className="hb-btn ghost sm" onClick={retry} disabled={loading}>Try again</button>
  </div>;
  if (error && !agenda) return failed("Calendar couldn’t be refreshed.");
  if (!agenda) return <div className="hb-today-skeleton" aria-hidden="true"><i /><i /></div>;
  const events = agenda.events ?? [];
  const connect = unconnected.has(agenda.reason);
  // A calendar that failed (reason "partial", or none) leaves the agenda incomplete too, and may leave it empty.
  if (!agenda.complete && !events.length && !connect) return failed(agenda.warning || "Some calendar data was unavailable.");
  if (!agenda.complete && connect) return <>
    <p>Connect Google Calendar and today’s meetings appear here.</p>
    <a className="hb-today-connect" href={CALENDAR_GUIDE} target="_blank" rel="noopener noreferrer">How to connect<span className="sr-only"> (opens in a new tab)</span></a>
  </>;
  return <>
    {!agenda.complete && <p className="hb-today-empty">{agenda.warning || "Some calendar data was unavailable."}</p>}
    {events.length ? <ul className="hb-today-runs">
      {events.slice(0, shownEvents).map((event, index) => <li key={`${event.start}-${index}`}>
        <time className="hb-today-time" dateTime={event.start}>
          {event.allDay ? "All day" : new Date(event.start).toLocaleTimeString([], { timeZone: agenda.timezone || undefined, hour: "2-digit", minute: "2-digit", hourCycle: "h23" })}
        </time>
        <span className="grow">
          {event.link ? <a href={event.link} target="_blank" rel="noopener noreferrer">{event.title || "Untitled event"}</a> : event.title || "Untitled event"}
          {event.calendar && <small> · {event.calendar}</small>}
        </span>
      </li>)}
    </ul> : <p className="hb-today-empty">No events on your selected calendars today.</p>}
    {events.length > shownEvents && <a href="https://calendar.google.com/" target="_blank" rel="noopener noreferrer">See the rest in Calendar</a>}
  </>;
}

// The Today panel as a modal sheet; every way out closes the dialog before onClose moves focus.
export function TodaySheet({ onClose, children }: { onClose: () => void; children: (headingId: string) => ReactNode }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const heading = useId();
  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (!element.open) element.showModal();
    // The title first, so a screen reader hears where it is and Enter can't act by accident.
    element.querySelector<HTMLElement>(`[id="${CSS.escape(heading)}"]`)?.focus();
    return () => { if (element.open) element.close(); };
  }, [heading]);
  const close = () => dialog.current?.close();
  return <dialog ref={dialog} className="hb-today-sheet" aria-labelledby={heading} onClose={onClose}
    onClick={event => { if (event.target === event.currentTarget) close(); }}>
    <div className="hb-today-sheet-in">
      <button type="button" className="hb-icon-btn hb-today-close" aria-label="Close Today" onClick={close}>×</button>
      {children(heading)}
    </div>
  </dialog>;
}
