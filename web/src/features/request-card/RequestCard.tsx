import { useId, useLayoutEffect, useRef } from "react";
import { Link } from "react-router-dom";
import type { TaskApproval } from "../../api";
import { TaskDecisionButtons } from "../pending-decisions";
import { RequestActions } from "../request-actions";
import { HobPortrait } from "../hob-portrait";
import type { Job } from "../../lib/model";
import { requestCopy } from "../../lib/presentation";
import { moveFocus } from "../../lib/focus";
import { Button } from "../../ui/button";
import "./request-card.css";

export interface RequestCardProps {
  bot: string;
  name: string;
  job?: Job;
  approval?: TaskApproval;
  demo?: boolean;
  /** A hob's chat question, answered in its conversation. */
  question?: string;
  onLater?: () => void;
  /** Set on the card Later moved to, so focus follows. */
  focusLater?: boolean;
}

export function RequestCard({ bot, name, job, approval, demo, question, onLater, focusLater }: RequestCardProps) {
  const heading = useId();
  const later = useRef<HTMLButtonElement>(null);
  const copy = question === undefined
    ? requestCopy({ name, job, approval, demo })
    : { heading: `${name} has a question`, detail: question || "A conversation needs your answer." };
  // Runs before the list round it looks for somewhere to send focus.
  useLayoutEffect(() => { if (focusLater) moveFocus(null, later.current); }, [focusLater]);
  return <article className="hb-request-card" aria-labelledby={heading}>
    <div className="hb-request-card-head">
      <HobPortrait bot={bot} size={44} />
      <h2 id={heading}>{copy.heading}</h2>
    </div>
    <p>{copy.detail}</p>
    <div className="hb-request-card-actions">
      {approval && <TaskDecisionButtons task={approval} />}
      {question === undefined
        ? <RequestActions bot={bot} name={name} job={job} approval={approval} task={approval?.id} demo={demo} describedBy={heading}
            fallback={approval ? `/approvals/${encodeURIComponent(approval.id)}` : job?.task ? `/approvals/${encodeURIComponent(job.task)}` : `/jobs/${encodeURIComponent(job?.id ?? "")}`} />
        : <Link className="hb-btn primary" to={`/bots/${encodeURIComponent(bot)}`} aria-describedby={heading}>Answer</Link>}
      {onLater && <Button ref={later} describedBy={heading} onClick={onLater}>Later</Button>}
    </div>
  </article>;
}
