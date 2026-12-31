import type { ReactNode } from "react";
import "./job-board.css";

/** Talk, what has been done and what was asked side by side, with anything else below. */
export function JobBoard({ talk, record, brief, more, stacked }: { talk: ReactNode; record: ReactNode; brief: ReactNode; more?: ReactNode; stacked?: boolean }) {
  const [first, second, third] = [<div key="talk" className="hb-job-board-talk">{talk}</div>, <div key="record" className="hb-job-board-record">{record}</div>, <div key="brief" className="hb-job-board-brief">{brief}</div>];
  // Phones read the record first, with the reply box last.
  return <div className="hb-job-board">
    {stacked ? [second, third, first] : [first, second, third]}
    <div className="hb-job-board-more">{more}</div>
  </div>;
}
