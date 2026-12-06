import { useEffect, useMemo, useState } from "react";
import { Link } from "react-router-dom";
import type { TaskApproval } from "../api";
import { useLoad } from "../components/ui";
import { hearthApi, type Snapshot } from "./model";
import { Icon } from "./Icon";
import type { InboxSummary } from "./presentation";

type DailyEvent = { title: string; start: string; allDay: boolean; calendar: string; link?: string };
type Agenda = { events: DailyEvent[]; complete: boolean; warning?: string; timezone: string };
type BriefPrompt = { bot: string; reason: string };

function briefStorageKey(user: string, team?: string) {
  return `hob-daily-brief:${JSON.stringify([user, team ?? ""])}`;
}

function useBriefPreference(key: string) {
  const [override, setOverride] = useState<{ key: string; value: string | null }>();
  const stored = useMemo(() => {
    try { return localStorage.getItem(key); }
    catch { return null; }
  }, [key]);
  const setValue = (value: string | null) => {
    setOverride({ key, value });
    try {
      if (value === null) localStorage.removeItem(key);
      else localStorage.setItem(key, value);
    } catch { /* keep the preference for the current session */ }
  };
  return [override?.key === key ? override.value : stored, setValue] as const;
}

export function useDailyBriefVisibility(user: string, team?: string) {
  const [preference, setPreference] = useBriefPreference(briefStorageKey(user, team));
  return [preference !== "hidden", (visible: boolean) => setPreference(visible ? null : "hidden")] as const;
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

export function inboxDecisions(waiting: ReturnType<typeof recentInbox>["waiting"], approvals: TaskApproval[], prompts: BriefPrompt[]) {
  const linked = new Set(waiting.map(job => job.task));
  return [
    ...waiting.map(job => ({ id: `job:${job.id}`, title: job.title, to: `/jobs/${encodeURIComponent(job.id)}`, status: job.state === "uncertain" ? "Outcome uncertain" : "Needs you" })),
    ...approvals.filter(approval => !linked.has(approval.id)).map(approval => ({ id: `approval:${approval.id}`, title: approval.operation?.summary || approval.operation?.action || "Review requested action", to: `/approvals/${encodeURIComponent(approval.id)}`, status: "Needs you" })),
    ...prompts.map(prompt => ({ id: `prompt:${prompt.bot}`, title: prompt.reason || "A conversation needs your answer", to: `/bots/${encodeURIComponent(prompt.bot)}`, status: "Needs you" })),
  ];
}

function agendaDate(now: number, zone: string) {
  try { return new Intl.DateTimeFormat("en-CA", { timeZone: zone, dateStyle: "short" }).format(now); }
  catch { return new Date(now).toISOString().slice(0, 10); }
}

export function DailyBrief({
  state,
  user,
  team,
  inbox,
  approvals,
  prompts,
  onDismiss,
}: {
  state: Snapshot;
  user: string;
  team?: string;
  inbox: InboxSummary;
  approvals: TaskApproval[];
  prompts: BriefPrompt[];
  onDismiss: () => void;
}) {
  const zone = state.prefs.timezone || "UTC";
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const tick = () => setNow(Date.now());
    const interval = setInterval(tick, 15_000);
    document.addEventListener("visibilitychange", tick);
    return () => {
      clearInterval(interval);
      document.removeEventListener("visibilitychange", tick);
    };
  }, []);
  const day = agendaDate(now, zone);
  const storageKey = briefStorageKey(user, team);
  const [viewedDay, setViewedDay] = useBriefPreference(`${storageKey}:opened`);
  const disclosureKey = JSON.stringify([storageKey, day]);
  const [disclosure, setDisclosure] = useState(() => ({ key: disclosureKey, open: viewedDay !== day }));
  const open = disclosure.key === disclosureKey ? disclosure.open : viewedDay !== day;
  const { data, loading, error, reload } = useLoad(
    async () => ({
      day,
      zone,
      agenda: await hearthApi.get<Agenda>(`daily-agenda?timezone=${encodeURIComponent(zone)}`),
    }),
    [zone, day],
  );
  const agenda = data?.day === day && data.zone === zone ? data.agenda : undefined;
  const { deliveries, waiting } = recentInbox(state, team, now);
  const decisions = inboxDecisions(waiting, approvals, prompts);
  const events = agenda?.events ?? [];
  const upcoming = events.find((event) => !event.allDay && Date.parse(event.start) >= now);
  const counts = [
    inbox.needsYou && `${inbox.needsYou} needs you`,
    deliveries.length && `${deliveries.length} delivered`,
    events.length && `${events.length} calendar ${events.length === 1 ? "event" : "events"}`,
  ].filter(Boolean);
  return (
    <section className="hb-daily-brief">
      <button
        type="button"
        className="hb-icon-btn hb-daily-brief-dismiss"
        onClick={onDismiss}
        aria-label="Dismiss brief"
        title="Dismiss brief (restore in Settings)"
      >
        ×
      </button>
      <details key={disclosureKey} open={open} onToggle={event => {
        const expanded = event.currentTarget.open;
        setDisclosure({ key: disclosureKey, open: expanded });
        if (expanded) setViewedDay(day);
      }}>
        <summary>
          <Icon name="book" size={18} />
          <strong>Today’s brief</strong>
          {counts.length > 0 && <small>{counts.join(" · ")}</small>}
        </summary>
        <div className="hb-daily-brief-grid">
          <section aria-label="Today’s calendar">
            <h2>Calendar today</h2>
            {loading && !agenda && <p>Checking your selected calendars…</p>}
            {error && <p>Calendar couldn’t be refreshed.</p>}
            {agenda && !agenda.complete && <p>{agenda.warning || "Some calendar data was unavailable."}</p>}
            {agenda?.complete && !events.length && <p>No events on your selected calendars today.</p>}
            <ul>
              {events.slice(0, 5).map((event, index) => (
                <li key={`${event.start}-${index}`}>
                  <strong>
                    {event.allDay
                      ? "All day"
                      : new Date(event.start).toLocaleTimeString([], {
                          timeZone: agenda?.timezone,
                          hour: "numeric",
                          minute: "2-digit",
                        })}
                  </strong>
                  {" · "}
                  {event.link ? (
                    <a href={event.link} target="_blank" rel="noopener noreferrer">
                      {event.title || "Untitled event"}
                    </a>
                  ) : (
                    event.title || "Untitled event"
                  )}
                  {event.calendar && <small> · {event.calendar}</small>}
                </li>
              ))}
            </ul>
            {events.length > 5 && (
              <a href="https://calendar.google.com/" target="_blank" rel="noopener noreferrer">
                See the rest in Calendar
              </a>
            )}
          </section>
          <section aria-label="Workshop Inbox changes">
            <h2>Workshop Inbox</h2>
            {!!decisions.length && (
              <ul>
                {decisions.slice(0, 3).map((decision) => (
                  <li key={decision.id}>
                    <span>{decision.status} · </span>
                    <Link to={decision.to}>{decision.title}</Link>
                  </li>
                ))}
              </ul>
            )}
            {deliveries.length ? (
              <>
                <p>Delivered in the last 24 hours</p>
                <ul>
                  {deliveries.slice(0, 3).map((item) => (
                    <li key={item.id}>
                      <Link to={`/inbox/${encodeURIComponent(item.id)}`}>{item.title}</Link>
                    </li>
                  ))}
                </ul>
              </>
            ) : (
              <p>No new deliveries in the last 24 hours.</p>
            )}
            {decisions.length > 3 || deliveries.length > 3 ? <Link to="/inbox">Open Inbox</Link> : null}
          </section>
        </div>
        <div className="hb-daily-brief-next">
          {decisions[0] ? (
            <Link to={decisions[0].to}>Next step: Review {decisions[0].title}</Link>
          ) : upcoming?.link ? (
            <a href={upcoming.link} target="_blank" rel="noopener noreferrer">
              Next step: Prepare for {upcoming.title || "the next event"}
            </a>
          ) : deliveries[0] ? (
            <Link to={`/inbox/${encodeURIComponent(deliveries[0].id)}`}>Next step: Read {deliveries[0].title}</Link>
          ) : null}
          <button className="hb-text-btn" type="button" onClick={() => void reload()} disabled={loading}>
            Refresh calendar
          </button>
        </div>
      </details>
    </section>
  );
}
