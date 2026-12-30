import { useId } from "react";
import { Link } from "react-router-dom";
import { RequestActions } from "../../hearth/ApprovalDrawer";
import { WorkProgress } from "../../hearth/HobProgress";
import { threadPath } from "../../hearth/jobThreads";
import { age, listTime, nextRunParts, requestCopy } from "../../hearth/presentation";
import type { HobNowView } from "../../lib/hobNow";
import "./hob-now.css";

const jobPath = (id: string) => `/jobs/${encodeURIComponent(id)}`;
const number = (n?: number) => n ? <span className="hb-now-number">HOB-{n} </span> : null;

/** The bold line on what a hob is doing, and what goes with it. */
export function HobNow({ now }: { now: HobNowView }) {
  const question = useId();
  const { bot, name, status, request, approval, ask, review, active, handed, delivery, next, progress, demo } = now;
  const lastDelivered = delivery && <p className="hb-now-delivered"><span className="hb-now-quiet">Last delivered </span>
    <Link to={`/inbox/${encodeURIComponent(delivery.id)}`}>{delivery.title}</Link> <time dateTime={delivery.date}>{listTime(delivery.date)}</time></p>;
  // A request still waits while its hob rests, so both are said.
  const resting = status === "Off duty" && <p className="hb-now-line">Resting</p>;
  if (request || ask) {
    const copy = requestCopy({ name, job: request, approval: request ? approval : ask, demo });
    const since = request?.created ?? ask?.createdAt;
    return <div className="hb-now">
      {resting}
      <p className="hb-now-line" id={question}>{copy.heading}</p>
      <p>{copy.detail}</p>
      <p className="hb-now-quiet">{request ? <>{number(request.number)}{request.title}</> : ask?.operation?.summary || "Task approval"}{since && `, paused ${age(since).replace("Just now", "just now")}`}</p>
      <RequestActions bot={bot.id} name={name} job={request} approval={request ? approval : ask} task={ask?.id} demo={demo} describedBy={question}
        fallback={request ? jobPath(request.id) : `/approvals/${encodeURIComponent(ask!.id)}`} />
    </div>;
  }
  if (review) {
    const copy = requestCopy({ name, job: review });
    // Other work and the last result stay reachable beside the review.
    return <div className="hb-now">
      {resting}
      <p className="hb-now-line" id={question}>{copy.heading}</p>
      <p className="hb-now-quiet">{number(review.number)}{review.title}</p>
      <p>{copy.detail}</p>
      <Link className="hb-btn" to={jobPath(review.id)} aria-describedby={question}>Review what happened</Link>
      {active ? <><p className="hb-now-quiet">Also working on <Link to={jobPath(active.id)}>{active.title}</Link></p>
        <Link className="hb-now-link" to={threadPath(active.id)}>Open job thread</Link></> : lastDelivered}
    </div>;
  }
  if (status === "Working") {
    const thread = active ?? handed;
    return <div className="hb-now">
      <p className="hb-now-line">{active ? <>{number(active.number)}{active.title}</> : "In a conversation"}{progress?.percent !== undefined && <span className="hb-now-percent"> {progress.percent}%</span>}</p>
      <WorkProgress view={progress} label={`${name}'s progress`} fallback={active ? `In progress · started ${age(active.created).toLowerCase()}` : "In progress"} />
      <Link className="hb-now-link" to={thread ? threadPath(thread.id) : `/bots/${encodeURIComponent(bot.id)}`}>{thread ? "Open job thread" : `Watch ${name} work`}</Link>
    </div>;
  }
  const run = next && nextRunParts(next.next);
  return <div className="hb-now">
    <p className="hb-now-line">{status === "Off duty" ? "Resting" : "Ready for a job"}</p>
    {lastDelivered ?? (status !== "Off duty" && <p className="hb-now-quiet">Nothing delivered yet.</p>)}
    {next && run && <p className="hb-now-next"><span className="hb-now-quiet">Next </span><time dateTime={next.next}>{run.time}, {run.day}</time>: {next.title}</p>}
  </div>;
}
