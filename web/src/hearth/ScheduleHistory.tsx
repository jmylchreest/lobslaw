import { Link } from "react-router-dom";
import { date, type RoutineOccurrence } from "./model";

export function ScheduleHistory({ history, keptJobs }: { history?: RoutineOccurrence[]; keptJobs: Set<string> }) {
  if (!history?.length) return null;
  return (
    <details className="hb-schedule-history">
      <summary>Run history</summary>
      <ul className="hb-joblist">
        {history.map((h, i) => (
          <li key={`${h.at}-${i}`}>
            {date(h.at)} · {h.outcome}
            {h.manual && " · by hand"}
            {h.job && (keptJobs.has(h.job)
              ? <> · <Link className="hb-text-btn" to={`/jobs/${encodeURIComponent(h.job)}`}>Job</Link></>
              : " · job no longer kept")}
            {h.inbox && <> · Inbox item {h.inbox}</>}
            {h.task && <> · <Link className="hb-text-btn" to={`/approvals/${encodeURIComponent(h.task)}`}>Task</Link></>}
            {h.execution && <> · Execution: {h.execution}</>}
            {h.approval && <> · Approval: {h.approval}</>}
            {h.delivery && <> · Delivery: {h.delivery}</>}
          </li>
        ))}
      </ul>
    </details>
  );
}
