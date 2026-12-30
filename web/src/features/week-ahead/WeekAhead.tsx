import { use, useState } from "react";
import { HobPortrait, PortraitSlots } from "../../hearth/HobPortrait";
import "./week-ahead.css";

export interface WeekEntry { key: string; time: string; title: string; often: string; bot: string; paused: boolean }
export interface WeekColumn { date: string; entries: WeekEntry[] }

// The same order as the file cards.
const TINTS = ["green", "peach", "blue"];

const words = (date: string, options: Intl.DateTimeFormatOptions) =>
  new Date(`${date}T00:00:00Z`).toLocaleDateString("en-GB", { ...options, timeZone: "UTC" });
const longDay = (date: string) => words(date, { weekday: "long", day: "numeric", month: "long" }).replace(",", "");
const dayNumber = (date: string) => words(date, { day: "numeric" });

/** Seven columns, today first. */
export function WeekColumns({ days }: { days: WeekColumn[] }) {
  const slots = use(PortraitSlots);
  return <div className="hb-week" role="group" aria-label="The next seven days" tabIndex={0}>
    {days.map((day, i) => <section key={day.date} className="hb-week-day" data-today={i ? undefined : true} aria-label={longDay(day.date)}>
      <p className="hb-week-head"><span>{i ? words(day.date, { weekday: "short" }) : "Today"}</span><strong>{dayNumber(day.date)}</strong></p>
      <ul>
        {day.entries.map(entry => <li key={entry.key} data-tint={entry.paused ? undefined : TINTS[(slots.get(entry.bot) ?? 0) % TINTS.length]}>
          <strong>{entry.time || "All day"}</strong>
          <span>{entry.title}</span>
          {entry.paused && <span>Paused</span>}
        </li>)}
      </ul>
    </section>)}
  </div>;
}

/** The phone form: pick a day, read it as a list. */
export function WeekList({ days, partial }: { days: WeekColumn[]; partial?: boolean }) {
  const [picked, setPicked] = useState("");
  // The day picked may be over.
  const day = days.find(d => d.date === picked) ?? days[0];
  return <div className="hb-week-list">
    <div className="hb-week-strip" role="group" aria-label="Day">
      {days.map(d => <button type="button" key={d.date} aria-pressed={d === day} aria-label={longDay(d.date)} onClick={() => setPicked(d.date)}>
        <span>{words(d.date, { weekday: "short" })}</span><strong>{dayNumber(d.date)}</strong>
      </button>)}
    </div>
    <h2>{longDay(day.date)}</h2>
    {day.entries.length ? <ul>
      {day.entries.map(entry => <li key={entry.key} data-paused={entry.paused || undefined}>
        <strong>{entry.time || "All day"}</strong>
        <HobPortrait bot={entry.bot} size={36} />
        <span><strong>{entry.title}</strong><span>{entry.often}{entry.paused && " · Paused"}</span></span>
      </li>)}
    </ul> : <p>{partial ? "No known runs on this day." : "Nothing on this day."}</p>}
  </div>;
}
