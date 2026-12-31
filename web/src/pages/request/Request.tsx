import { useContext, useEffect, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { RequestReview, SampleReview } from "../../features/request-review";
import { Beside } from "../../frame/beside";
import { useDesk } from "../../frame/DeskProvider";
import { botName, isSampleRequest } from "../../hearth/presentation";
import { TASK_DECIDED, taskState } from "../../lib/taskDecision";
import { ScenePage } from "../../templates/scene-page";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Card } from "../../ui/card";
import { useRequestRecord } from "./useRequestRecord";

const path = (id: string) => `/approvals/${encodeURIComponent(id)}`;

export function Request() {
  const { taskId = "" } = useParams();
  // Nothing typed or said about one request carries to the next.
  return <RequestView key={taskId} taskId={taskId} />;
}

export function RequestView({ taskId }: { taskId: string }) {
  const { state, bots, approvals } = useDesk();
  const [sampleJob] = useState(() => taskId === "sample" ? state.jobs?.find(job => isSampleRequest(job, state.demo))?.id : undefined);
  const sample = state.jobs?.find(job => job.id === sampleJob);
  const { record, problem, reload, accept } = useRequestRecord(sampleJob ? undefined : taskId);
  const asker = record?.actor.startsWith("bot:") ? record.actor.slice(4) : undefined;
  const beside = useContext(Beside);
  // The panel can't find the hob for a request outside the first list.
  useEffect(() => { if (asker) beside?.pick(asker); }, [asker, beside]);

  const bot = sample?.bot ?? asker;
  const name = bot ? botName(bots, bot) : record?.actor.replace(/^user:/, "") ?? "";
  const job = record && state.jobs?.find(job => job.task === record.id && job.bot === asker);
  const status = record && taskState(record);
  const title = problem === "gone" ? "That request has gone"
    : sample ? `${name} needs your approval`
    : !record ? "Request"
    : status === "waiting" ? record.operation?.requiresBudgetExtension ? `${name} has reached the limit` : `${name} needs your approval`
    : status === "outcome_unknown" ? `${name}’s last step may have run`
    : `${name}’s request`;
  const about = sample ?? job;
  const intro = about ? `For ${about.title}` : record?.coordinatorConversation ? "From your conversation" : undefined;
  const next = approvals.find(other => other.id !== taskId && taskState(other) === "waiting");

  return <ScenePage title={title} intro={intro} actions={<ButtonLink icon="back" to="/approvals">All requests</ButtonLink>}>
    {sample ? <SampleReview job={sample} name={name} />
      : record ? <RequestReview task={record} name={name} bot={asker} job={job} stale={problem === "failed"} reload={reload}
        onAccepted={answer => { accept(answer); window.dispatchEvent(new Event(TASK_DECIDED)); }} nextTo={next && path(next.id)} />
      : problem === "gone" ? <Card title="Nothing to decide here" foot={<><Link to="/approvals">See all requests</Link><Link to="/">Go to Home</Link></>}>
        <p>It may have been answered elsewhere, or removed.</p>
      </Card>
      : problem === "failed" ? <Card title="Couldn’t load this request" foot={<Button onClick={() => void reload()}>Try again</Button>}>
        <p role="alert">Nothing has been decided.</p>
      </Card>
      : <Card title="Opening the request" busy><p>One moment.</p></Card>}
  </ScenePage>;
}
