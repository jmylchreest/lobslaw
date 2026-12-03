import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { ApiError } from "../api";
import { useLoad } from "../components/ui";
import { hearthApi, type Snapshot } from "./model";
import { Icon } from "./Icon";

type DailyEvent = { title: string; start: string; allDay: boolean; calendar: string; link?: string };
type Agenda = { events: DailyEvent[]; complete: boolean; warning?: string; timezone: string };

export function useDailyBriefVisibility(user: string, team?: string) {
  const key = `hob-daily-brief:${JSON.stringify([user, team ?? ""])}`;
  const [overrides, setOverrides] = useState<Record<string, boolean>>({});
  const stored = useMemo(() => {
    try { return localStorage.getItem(key) !== "hidden"; }
    catch { return true; }
  }, [key]);
  const setVisible = (value: boolean) => {
    setOverrides(current => ({ ...current, [key]: value }));
    try {
      if (value) localStorage.removeItem(key);
      else localStorage.setItem(key, "hidden");
    } catch { /* keep the preference for the current session */ }
  };
  return [overrides[key] ?? stored, setVisible] as const;
}

export function recentInbox(state: Snapshot, team: string | undefined, now: number) {
  const belongs = (record: { team: string }) => !team || record.team === team;
  const deliveries = (state.deliveries ?? []).filter(delivery => {
    const at = Date.parse(delivery.date);
    return belongs(delivery) && !delivery.archived && at <= now && at >= now - 86_400_000;
  }).sort((a, b) => Date.parse(b.date) - Date.parse(a.date));
  const waiting = (state.jobs ?? []).filter(job => belongs(job) && (job.state === "waiting" || job.state === "uncertain"));
  return { deliveries, waiting };
}

export function DailyBrief({ state, team, onDismiss }: { state: Snapshot; team?: string; onDismiss: () => void }) {
  const zone = state.prefs.timezone || "UTC";
  const { data, loading, error, reload } = useLoad(() => hearthApi.get<Agenda>(`daily-agenda?timezone=${encodeURIComponent(zone)}`), [zone]);
  const now = Date.now();
  const { deliveries, waiting } = recentInbox(state, team, now);
  const events = data?.events ?? [];
  const upcoming = events.find(event => !event.allDay && Date.parse(event.start) >= now);
  const count = deliveries.length + waiting.length;
  return <section className="hb-daily-brief">
    <button type="button" className="hb-icon-btn hb-daily-brief-dismiss" onClick={onDismiss} aria-label="Dismiss brief" title="Dismiss brief (restore in Settings)">×</button>
    <details>
    <summary><Icon name="book" size={18}/><strong>Today’s brief</strong><small>{count} inbox {count === 1 ? "item" : "items"}{data ? ` · ${events.length} calendar ${events.length === 1 ? "event" : "events"}` : ""}</small></summary>
    <div className="hb-daily-brief-grid">
      <section aria-label="Today’s calendar"><h2>Calendar today</h2>
        {loading && !data && <p>Checking your selected calendars…</p>}
        {error && <p>{error instanceof ApiError && error.status === 404 ? "Calendar isn’t connected on this node." : "Calendar couldn’t be refreshed."}</p>}
        {data && !data.complete && <p>{data.warning || "Some calendar data was unavailable."}</p>}
        {data?.complete && !events.length && <p>No events on your selected calendars today.</p>}
        <ul>{events.slice(0, 5).map((event, index) => <li key={`${event.start}-${index}`}>
          <strong>{event.allDay ? "All day" : new Date(event.start).toLocaleTimeString([], { timeZone: data?.timezone, hour: "numeric", minute: "2-digit" })}</strong>{" · "}
          {event.link ? <a href={event.link} target="_blank" rel="noreferrer">{event.title || "Untitled event"}</a> : event.title || "Untitled event"}
          {event.calendar && <small> · {event.calendar}</small>}
        </li>)}</ul>
        {events.length > 5 && <a href="https://calendar.google.com/" target="_blank" rel="noreferrer">See the rest in Calendar</a>}
      </section>
      <section aria-label="Workshop Inbox changes"><h2>Workshop Inbox</h2>
        {!!waiting.length && <ul>{waiting.slice(0, 2).map(job => <li key={job.id}><span>{job.state === "uncertain" ? "Outcome uncertain" : "Needs you"} · </span><Link to={`/jobs/${encodeURIComponent(job.id)}`}>{job.title}</Link></li>)}</ul>}
        {deliveries.length ? <><p>Delivered in the last 24 hours</p><ul>{deliveries.slice(0, 3).map(item => <li key={item.id}><Link to={`/inbox/${encodeURIComponent(item.id)}`}>{item.title}</Link></li>)}</ul></> : <p>No new deliveries in the last 24 hours.</p>}
        {waiting.length > 2 || deliveries.length > 3 ? <Link to="/inbox">Open Inbox</Link> : null}
      </section>
    </div>
    <div className="hb-daily-brief-next">
      {waiting[0] ? <Link to={`/jobs/${encodeURIComponent(waiting[0].id)}`}>Next step: Review {waiting[0].title}</Link>
        : upcoming?.link ? <a href={upcoming.link} target="_blank" rel="noreferrer">Next step: Prepare for {upcoming.title || "the next event"}</a>
        : deliveries[0] ? <Link to={`/inbox/${encodeURIComponent(deliveries[0].id)}`}>Next step: Read {deliveries[0].title}</Link> : null}
      <button className="hb-text-btn" type="button" onClick={() => void reload()} disabled={loading}>Refresh calendar</button>
    </div>
    </details>
  </section>;
}
