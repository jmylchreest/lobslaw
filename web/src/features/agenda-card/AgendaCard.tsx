import { Link } from "react-router-dom";
import { Icon } from "../../hearth/Icon";
import type { DailyAgenda } from "../../hearth/model";
import { CALENDAR_GUIDE, type DayRow } from "../../lib/today";
import { Button } from "../../ui/button";
import { Card } from "../../ui/card";
import "./agenda-card.css";

/** Reasons that mean there is no calendar to read yet, rather than one that failed. */
const unconnected = new Set<DailyAgenda["reason"]>(["not_configured", "no_calendars"]);

export interface AgendaCardProps {
  title: string;
  rows: readonly DayRow[];
  agenda?: DailyAgenda;
  loading?: boolean;
  failed?: boolean;
  moreEvents?: boolean;
  noSchedules?: boolean;
  onRetry: () => void;
}

/** Today's calendar and the runs coming up, with why the calendar is missing. */
export function AgendaCard({ title, rows, agenda, loading, failed, moreEvents, noSchedules, onRetry }: AgendaCardProps) {
  const missing = !!agenda && unconnected.has(agenda.reason);
  return <Card title={title} busy={loading && !agenda} icon={<Icon name="calendar" />} foot={<>
    <Link to="/schedules">See the week</Link>
    {noSchedules && <Link to="/schedules/new">New schedule</Link>}
    {moreEvents && <a href="https://calendar.google.com/" target="_blank" rel="noopener noreferrer">See the rest in Calendar</a>}
  </>}>
    {rows.length > 0 && <ul className="hb-agenda">{rows.map(row => <li key={row.key}>
      <time dateTime={row.at}>{row.time}</time>
      {row.to ? <Link to={row.to}>{row.label}</Link> : row.href ? <a href={row.href} target="_blank" rel="noopener noreferrer">{row.label}</a> : <span>{row.label}</span>}
    </li>)}</ul>}
    {failed ? <div className="hb-agenda-failed" role="alert">
      <p>Calendar couldn’t be refreshed.</p>
      <Button onClick={onRetry}>Try again</Button>
    </div> : !agenda ? <p>Loading the calendar…</p>
      : missing ? <p>No calendar connected. <a href={CALENDAR_GUIDE} target="_blank" rel="noopener noreferrer">How to connect<span className="sr-only"> (opens the guide in a new tab)</span></a></p>
        : <>
          {!agenda.complete && <p>{agenda.warning || "Some calendar data was unavailable."}</p>}
          {agenda.complete && !rows.length && <p>Nothing else in today’s diary.</p>}
        </>}
    {noSchedules && <p>No schedules yet.</p>}
  </Card>;
}
