import { useId } from "react";
import { Link } from "react-router-dom";
import { WorkProgress } from "../../hearth/HobProgress";
import { threadPath } from "../../hearth/jobThreads";
import { age, listTime, nextRunParts, requestCopy } from "../../hearth/presentation";
import { RequestActions } from "../../hearth/requestActions";
import { oneLine } from "../../lib/hiddenText";
import type { HobNowView } from "../../lib/hobNow";
import "./hob-now.css";

const jobPath = (id: string) => `/jobs/${encodeURIComponent(id)}`;
const number = (n?: number) => n ? <span className="hb-now-number">HOB-{n} </span> : null;

/** The bold line on what a hob is doing, and what goes with it. */
export function HobNow({ now }: { now: HobNowView }) {
  const question = useId();
  const { bot, name, status, question: asked, unsure, blind, request, approval, ask, review, active, handed, delivery, next, progress, demo } = now;
  const lastDelivered = delivery && <p className="hb-now-delivered"><span className="hb-now-quiet">Last delivered </span>
    <Link to={`/inbox/${encodeURIComponent(delivery.id)}`}>{delivery.title}</Link> <time dateTime={delivery.date}>{listTime(delivery.date)}</time></p>;
  // Requests and running jobs carry on while a hob rests.
  const off = status === "Off duty";
  const finishing = off && active && <>
    <p className="hb-now-quiet">{active.state === "working" ? "Still finishing " : "Waiting until they’re back: "}<Link to={jobPath(active.id)}>{active.title}</Link></p>
    <Link className="hb-now-link" to={threadPath(active.id)}>Open job thread</Link>
  </>;
  const resting = off && <><p className="hb-now-line">Resting</p>{!review && finishing}</>;
  if (asked !== undefined) {
    const other = request ? jobPath(request.id) : ask ? `/approvals/${encodeURIComponent(ask.id)}` : review && jobPath(review.id);
    return <div className="hb-now">
      {resting}
      <p className="hb-now-line" id={question}>{name} has a question</p>
      <p>{asked || "A conversation needs your answer."}</p>
      <Link className="hb-btn primary" to={`/bots/${encodeURIComponent(bot.id)}`} aria-describedby={question}>Answer</Link>
      {other && <Link className="hb-now-link" to={other}>Also waiting for you: review it</Link>}
    </div>;
  }
  if (request || ask) {
    const copy = requestCopy({ name, job: request, approval: request ? approval : ask, demo });
    const since = request?.created ?? ask?.createdAt;
    return <div className="hb-now">
      {resting}
      <p className="hb-now-line" id={question}>{copy.heading}</p>
      <p className="hb-now-words">{copy.detail}</p>
      <p className="hb-now-quiet">{request ? <>{number(request.number)}{request.title}</> : oneLine(ask?.operation?.summary || "Task approval")}{since && `, paused ${age(since).replace("Just now", "just now")}`}</p>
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
      <p className="hb-now-words">{copy.detail}</p>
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
    {resting || <p className="hb-now-line">{unsure ?? "Ready for a job"}</p>}
    {lastDelivered ?? (!off && !blind && <p className="hb-now-quiet">Nothing delivered yet.</p>)}
    {next && run && <p className="hb-now-next"><span className="hb-now-quiet">Next </span><time dateTime={next.next}>{run.time}, {run.day}</time>: {next.title}</p>}
  </div>;
}
