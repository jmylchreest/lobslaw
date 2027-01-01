import { personName } from "../../lib/personName";
import { useContext, useLayoutEffect, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { RequestReview, SampleReview } from "../../features/request-review";
import { Beside } from "../../frame/beside";
import { useDesk } from "../../frame/DeskProvider";
import { botName, isSampleRequest } from "../../lib/presentation";
import { useDecision } from "../../lib/decisions";
import { useHeadingFromChat } from "../../lib/fromChat";
import { taskState, undecided } from "../../lib/taskDecision";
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
  const { state, roster, taskRecords, user, userName } = useDesk();
  useHeadingFromChat(path(taskId));
  const decision = useDecision(taskId);
  const [sampleJob] = useState(() => taskId === "sample" ? state.jobs?.find(job => isSampleRequest(job, state.demo))?.id : undefined);
  const sample = state.jobs?.find(job => job.id === sampleJob);
  const { record, problem, reload, accept } = useRequestRecord(sampleJob ? undefined : taskId);
  const asker = record?.actor.startsWith("bot:") ? record.actor.slice(4) : undefined;
  const beside = useContext(Beside);
  // The hob beside a request is not the reader's choice.
  useLayoutEffect(() => asker ? beside?.lend(asker) : undefined, [asker, beside]);

  const bot = sample?.bot ?? asker;
  const name = bot ? botName(roster, bot) : personName(record?.actor ?? "", user, userName, roster);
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
  const others = taskRecords.filter(other => other.id !== taskId && undecided(other));
  const next = others.find(other => taskState(other) === "waiting") ?? others[0];

  return <ScenePage low title={title} intro={intro} actions={<ButtonLink icon="back" to="/approvals">All requests</ButtonLink>}>
    {sample ? <SampleReview job={sample} name={name} />
      : record ? <RequestReview personOf={id => personName(id, user, userName, roster)} task={record} name={name} bot={asker} job={job} stale={problem === "failed"} reload={reload}
        onAccepted={accept} nextTo={next && path(next.id)} />
      : problem === "gone" ? <Card title="Nothing to decide here" foot={<><Link to="/approvals">See all requests</Link><Link to="/">Go to Home</Link></>}>
        <p>It may have been answered elsewhere, or removed.</p>
        {(decision?.phase === "refused" || decision?.phase === "lost") && <p>Your answer wasn’t confirmed.</p>}
      </Card>
      : problem === "failed" ? <Card title="Couldn’t load this request" foot={<Button onClick={() => void reload()}>Try again</Button>}>
        <p role="alert">It can’t be shown just now.</p>
      </Card>
      : <Card title="Opening the request" busy><p>One moment.</p></Card>}
  </ScenePage>;
}
