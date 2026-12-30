import { Link } from "react-router-dom";
import type { Bot } from "../../api";
import { HobPortrait } from "../../hearth/HobPortrait";
import { botName, listTime, type ActivityKind, type ActivityRow } from "../../hearth/presentation";
import { Card } from "../../ui/card";
import { EmptyNote } from "../../ui/empty-note";
import "./activity-card.css";

// Other kinds read well enough as plain words.
const TAGGED: readonly ActivityKind[] = ["Handoff", "Delivered", "Needs you"];
const today = (at: number) => new Date(at).toDateString() === new Date().toDateString();

/** What the hobs have been up to lately. */
export function ActivityCard({ rows, bots }: { rows: readonly ActivityRow[]; bots: Bot[] }) {
  return <div className="hb-activity">
    <Card title={rows.length && rows.every(row => today(row.at)) ? "Today" : "Activity"}>
      {rows.length ? <ol>
        {rows.map(row => <li key={row.id}>
          <time dateTime={new Date(row.at).toISOString()}>{listTime(row.at)}</time>
          <HobPortrait bot={row.bot} size={34} />
          <p><strong>{botName(bots, row.bot)}</strong> {row.text}{row.link && <> <Link to={row.link.to}>{row.link.label}</Link></>}{row.tail}</p>
          {TAGGED.includes(row.kind) && <span className="hb-activity-tag">{row.kind}</span>}
        </li>)}
      </ol> : <EmptyNote>Nothing has happened yet today. Handoffs, deliveries and requests show here.</EmptyNote>}
    </Card>
  </div>;
}
