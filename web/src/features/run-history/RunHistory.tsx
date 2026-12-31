import { Link } from "react-router-dom";
import { date, type Monitor, type RoutineOccurrence } from "../../hearth/model";
import "./run-history.css";

/** Runs as the server lists them, newest first. */
export function RunHistory({ history, keptJobs, zone }: { history?: RoutineOccurrence[]; keptJobs: Set<string>; zone: string }) {
  if (!history?.length) return null;
  return <details className="hb-run-history">
    <summary>Run history</summary>
    <ul>
      {history.map((h, i) => <li key={`${h.at}-${i}`}>
        {date(h.at, zone)} · {h.outcome}
        {h.manual && " · by hand"}
        {h.job && (keptJobs.has(h.job)
          ? <> · <Link to={`/jobs/${encodeURIComponent(h.job)}`}>Job</Link></>
          : " · job no longer kept")}
        {h.inbox && <> · Inbox item {h.inbox}</>}
        {h.task && <> · <Link to={`/approvals/${encodeURIComponent(h.task)}`}>Task</Link></>}
        {h.execution && <> · Execution: {h.execution}</>}
        {h.approval && <> · Approval: {h.approval}</>}
        {h.delivery && <> · Delivery: {h.delivery}</>}
      </li>)}
    </ul>
  </details>;
}

/** A watch's checks, kept oldest first and shown newest first. */
export function CheckHistory({ history, zone }: { history: Monitor["history"]; zone: string }) {
  if (!history?.length) return null;
  return <details className="hb-run-history">
    <summary>Check history</summary>
    <ul>{[...history].reverse().map(h => <li key={h.at}>{date(h.at, zone)} · {h.status}</li>)}</ul>
  </details>;
}
