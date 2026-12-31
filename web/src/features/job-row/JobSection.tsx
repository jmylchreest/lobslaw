import { Fragment, useId, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { HobPortrait } from "../../hearth/HobPortrait";
import type { JobRow } from "../../lib/jobRows";
import "./job-row.css";

/** A headed list of jobs, each one a link. */
export function JobSection({ title, count, rows, empty, foot }: { title: string; count?: number; rows: readonly JobRow[]; empty: string; foot?: ReactNode }) {
  const id = useId();
  return <section className="hb-job-section" aria-labelledby={id}>
    <h2 id={id} aria-label={count === undefined ? title : `${title}, ${count}`}>{title}{count !== undefined && <span>{count}</span>}</h2>
    {rows.length ? <ul>{rows.map(row => <Row key={row.key} row={row} />)}</ul> : <p>{empty}</p>}
    {foot}
  </section>;
}

function Row({ row: { bot, hob, title, to, detail, end, tone } }: { row: JobRow }) {
  const id = useId();
  return <li className={`hb-job-row${tone ? ` ${tone}` : ""}`}>
    <Link to={to} aria-labelledby={`${id}-title`} aria-describedby={`${id}-detail ${id}-end ${id}-hob`}>
      <HobPortrait bot={bot} size={40} />
      <span className="hb-job-words"><strong id={`${id}-title`}><bdi>{title}</bdi></strong><span id={`${id}-detail`}>{detail.map((part, i) => <Fragment key={i}>{i > 0 && " · "}<bdi>{part}</bdi></Fragment>)}</span></span>
      <span className="hb-job-end" id={`${id}-end`}>{end}</span>
      <span className="sr-only" id={`${id}-hob`}>{hob}</span>
    </Link>
  </li>;
}
