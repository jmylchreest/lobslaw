import { useMatch, useNavigate, Link } from "react-router-dom";
import type { Bot, InboxItem, TaskApproval } from "../api";
import { useChatSessions } from "../components/ChatSessions";
import { useApprovalDrawer } from "./ApprovalDrawer";
import { Portrait, useDesk } from "./Hearth";
import { threadLabel, threadPath, type JobThread } from "./jobThreads";
import type { Snapshot } from "./model";
import { BOARD_PATH, hobRequests, jobChips, phoneDecisions, type PhoneDecision } from "./phone";
import { botName, hobStatus, isSampleRequest, requestCopy, type InboxSummary } from "./presentation";

/** The phone header's Chat | Board toggle; each side opens its view. */
export function ChatBoardToggle() {
  const navigate = useNavigate();
  const home = !!useMatch("/"), bot = useMatch("/bots/:botId"), thread = !!useMatch("/threads/:threadId");
  const chat = home || thread || !!bot && bot.params.botId !== "new";
  const board = !!useMatch(BOARD_PATH);
  return <div className="hb-view-toggle" role="group" aria-label="View">
    <button type="button" aria-pressed={chat} onClick={() => navigate("/")}>Chat</button>
    <button type="button" aria-pressed={board} onClick={() => navigate(BOARD_PATH)}>Board</button>
  </div>;
}

/** The phone's chips row: each hob with its status ring and requests, then a chip per open job thread. */
export function PhoneChips({ bots, coordinator, state, approvals, work, inbox, threads, currentBot, currentThread }: {
  bots: Bot[]; coordinator?: Bot; state?: Snapshot; approvals: TaskApproval[]; work: InboxItem[]; inbox: InboxSummary;
  threads: readonly JobThread[]; currentBot?: string; currentThread?: string;
}) {
  const { sessions } = useChatSessions();
  const ordered = [...(coordinator ? [coordinator] : []), ...bots.filter(b => b.id !== coordinator?.id)];
  return <nav className="hb-chips" aria-label="Hobs and jobs">
    {ordered.map(b => {
      const status = hobStatus(b, state, approvals, sessions, work);
      const requests = hobRequests(inbox, sessions, b.id);
      const tone = status === "Working" ? "working" : status === "Needs you" ? "attention" : "";
      const current = currentBot === b.id;
      return <Link key={b.id} to={b.id === coordinator?.id ? "/" : `/bots/${encodeURIComponent(b.id)}`} className={`hb-chip-hob${current ? " active" : ""}`}
        aria-current={current ? "page" : undefined} aria-label={`${b.display_name || b.id}, ${status.toLowerCase()}${requests ? `, ${requests} ${requests === 1 ? "request" : "requests"}` : ""}`}>
        <span className={`hb-chip-ring ${tone}`} aria-hidden="true"><Portrait bot={b.id} size={18} /></span>
        <span aria-hidden="true">{b.display_name || b.id}</span>
        {requests > 0 && <span className="hb-count" aria-hidden="true">{requests}</span>}
      </Link>;
    })}
    {jobChips(threads).map(thread => {
      const current = currentThread === thread.id;
      const requests = thread.needs ? `, ${thread.needs} ${thread.needs === 1 ? "request" : "requests"}` : "";
      return <Link key={thread.id} to={threadPath(thread.id)} className={`hb-chip-job ${thread.tone}${current ? " active" : ""}`} aria-current={current ? "page" : undefined}>
        <span className="hb-chip-number" aria-hidden="true">{threadLabel(thread)}</span>
        <span className="sr-only">{threadLabel(thread)}, <bdi>{thread.title}</bdi>, {thread.state}{requests}</span>
        {thread.needs > 0 && <span className="hb-count" aria-hidden="true">{thread.needs}</span>}
      </Link>;
    })}
  </nav>;
}

const decisionText = (decision: PhoneDecision, name: string) =>
  decision.kind === "prompt" ? `${name} has a question`
    : decision.kind === "job" && decision.job.state === "uncertain" || decision.kind === "task" && decision.approval.state === "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN" ? `${name} needs you to check a step`
      : `${name} needs permission`;

/** The phone's one-line needs-you banner. Review opens the review drawer for a real request; the sample's one-click request and a hob's question open where they are answered. */
export function NeedsYouBanner() {
  const { inbox, threads, bots, state, taskRecords, coordinator } = useDesk();
  const drawer = useApprovalDrawer();
  const navigate = useNavigate();
  const { first, more } = phoneDecisions(inbox, threads);
  if (!first) return null;
  const name = botName(bots, first.bot);
  const chatPath = first.bot === coordinator?.id ? "/" : `/bots/${encodeURIComponent(first.bot)}`;
  const review = () => {
    if (first.kind === "task") return drawer?.open({ task: first.approval.id, bot: first.bot, heading: requestCopy({ name, approval: first.approval }).heading });
    if (first.kind === "prompt") return navigate(chatPath);
    const { job, thread } = first;
    if (job.task && !isSampleRequest(job, state.demo)) {
      const approval = taskRecords.find(t => t.id === job.task);
      return drawer?.open({ task: job.task, bot: job.bot, heading: requestCopy({ name, job, approval, demo: state.demo }).heading, job: job.id });
    }
    navigate(thread ? threadPath(thread.id) : chatPath);
  };
  const label = first.kind === "job" && first.thread ? threadLabel(first.thread) : undefined;
  return <button type="button" className="hb-phone-banner" onClick={review}>
    <span className="hb-phone-banner-mark" aria-hidden="true" />
    <span className="hb-phone-banner-text">{label && <><b>{label}</b> · </>}{decisionText(first, name)}{more > 0 && <span className="hb-phone-banner-more"> · {more} more</span>}</span>
    <span className="hb-phone-banner-action">Review</span>
  </button>;
}
