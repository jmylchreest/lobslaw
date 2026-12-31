import { useNavigate, Link } from "react-router-dom";
import type { Bot, InboxItem, TaskApproval } from "../api";
import { useChatSessions } from "../components/ChatSessions";
import { useDesk } from "./DeskProvider";
import { HobPortrait as Portrait } from "../features/hob-portrait";
import { threadLabel, threadPath, type JobThread } from "../lib/jobThreads";
import type { Snapshot } from "../lib/model";
import { hobRequests, jobChips, phoneDecisions, type PhoneDecision } from "./phone";
import { botName, hobStatus, isSampleRequest, type InboxSummary } from "../lib/presentation";

/** The phone's row of hobs, then open jobs. Whatever needs you comes first until it is answered. */
export function PhoneChips({ bots, coordinator, state, approvals, work, inbox, threads, currentBot }: {
  bots: Bot[]; coordinator?: Bot; state?: Snapshot; approvals: TaskApproval[]; work: InboxItem[]; inbox: InboxSummary;
  threads: readonly JobThread[]; currentBot?: string;
}) {
  const { sessions } = useChatSessions();
  const ordered = [...(coordinator ? [coordinator] : []), ...bots.filter(b => b.id !== coordinator?.id)];
  const chips = [
    ...ordered.map(b => {
      const status = hobStatus(b, state, approvals, sessions, work);
      const requests = hobRequests(inbox, sessions, b.id);
      const tone = status === "Working" ? "working" : status === "Needs you" ? "attention" : "";
      const current = currentBot === b.id;
      const chip = <Link key={`hob-${b.id}`} to={`/bots/${encodeURIComponent(b.id)}`} className={`hb-chip-hob${current ? " active" : ""}`}
        aria-current={current ? "page" : undefined} aria-label={`${b.display_name || b.id}, ${status.toLowerCase()}${requests ? `, ${requests} ${requests === 1 ? "request" : "requests"}` : ""}`}>
        <span className={`hb-chip-ring ${tone}`} aria-hidden="true"><Portrait bot={b.id} size={18} /></span>
        <span aria-hidden="true">{b.display_name || b.id}</span>
        {requests > 0 && <span className="hb-count" aria-hidden="true">{requests}</span>}
      </Link>;
      return { chip, asks: requests > 0 };
    }),
    ...jobChips(threads).map(thread => {
      const requests = thread.needs ? `, ${thread.needs} ${thread.needs === 1 ? "request" : "requests"}` : "";
      const chip = <Link key={`job-${thread.id}`} to={threadPath(thread.id)} className={`hb-chip-job ${thread.tone}`}>
        <span className="hb-chip-number" aria-hidden="true">{threadLabel(thread)}</span>
        <span className="sr-only">{threadLabel(thread)}, <bdi>{thread.title}</bdi>, {thread.state}{requests}</span>
        {thread.needs > 0 && <span className="hb-count" aria-hidden="true">{thread.needs}</span>}
      </Link>;
      return { chip, asks: thread.needs > 0 };
    }),
  ];
  return <nav className="hb-chips" aria-label="Hobs and jobs">
    {[...chips.filter(({ asks }) => asks), ...chips.filter(({ asks }) => !asks)].map(({ chip }) => chip)}
  </nav>;
}

const decisionText = (decision: PhoneDecision, name: string) =>
  decision.kind === "prompt" ? `${name} has a question`
    : decision.kind === "job" && decision.job.state === "uncertain" || decision.kind === "task" && decision.approval.state === "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN" ? `${name} needs you to check a step`
      : `${name} needs permission`;

/** The phone's one-line needs-you banner. Review opens the page for a real request; the sample's one-click request and a hob's question open where they are answered. */
export function NeedsYouBanner() {
  const { inbox, threads, bots, state } = useDesk();
  const navigate = useNavigate();
  const { first, more } = phoneDecisions(inbox, threads);
  if (!first) return null;
  const name = botName(bots, first.bot);
  const chatPath = `/bots/${encodeURIComponent(first.bot)}`;
  const review = () => {
    if (first.kind === "task") return navigate(`/approvals/${encodeURIComponent(first.approval.id)}`);
    if (first.kind === "prompt") return navigate(chatPath);
    const { job, thread } = first;
    if (job.task && !isSampleRequest(job, state.demo)) return navigate(`/approvals/${encodeURIComponent(job.task)}`);
    navigate(thread ? threadPath(thread.id) : chatPath);
  };
  const label = first.kind === "job" && first.thread ? threadLabel(first.thread) : undefined;
  return <button type="button" className="hb-phone-banner" onClick={review}>
    <span className="hb-phone-banner-mark" aria-hidden="true" />
    <span className="hb-phone-banner-text">{label && <><b>{label}</b> · </>}{decisionText(first, name)}{more > 0 && <span className="hb-phone-banner-more"> · {more} more</span>}</span>
    <span className="hb-phone-banner-action">Review</span>
  </button>;
}
