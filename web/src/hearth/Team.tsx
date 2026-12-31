import { Link } from "react-router-dom";
import type { Bot } from "../api";
import { useChatSessions } from "../components/ChatSessions";
import { RequestActions } from "./requestActions";
import { useDesk } from "../frame/DeskProvider";
import { Portrait } from "./Hearth";
import { age, hobRole, hobStatus, isActiveJob, listTime, nextRunParts, requestCopy, teamActivity, teamSummary, type ActivityKind, type ActivityRow, type HobStatus } from "./presentation";
import type { Delivery, Job, Routine } from "./model";
import { WorkProgress } from "./HobProgress";
import { threadPath, type JobThread } from "./jobThreads";
import { progressForHob, progressForWork, progressView, serverNow, type ProgressView } from "./progress";

const STATUS_TONE: Record<HobStatus, string> = { "Needs you": "asks", Working: "working", Available: "available", "Off duty": "off" };
const STATUS_ORDER: HobStatus[] = ["Needs you", "Working", "Available", "Off duty"];
// Handoffs, deliveries and requests get a tag; other activity reads well enough as plain text.
const ACTIVITY_TAG: Partial<Record<ActivityKind, string>> = { Handoff: "handoff", Delivered: "delivered", "Needs you": "asks" };

/** The Team page: one card per hob with what it is doing now, beside the team's recent activity. */
export function Team() {
  const { bots, state, approvals, work, inbox, taskRecords, threads, newJob } = useDesk();
  const { sessions } = useChatSessions();
  const people = bots.map(b => {
    const jobs = (state.jobs || []).filter(j => j.bot === b.id);
    const request = jobs.find(j => j.state === "waiting");
    // A real task approval with no job behind it still belongs on its hob's card.
    const ask = request ? undefined : inbox.otherApprovals.find(a => a.actor === `bot:${b.id}`);
    const review = request || ask ? undefined : jobs.find(j => j.state === "uncertain");
    const active = jobs.find(isActiveJob);
    const delivery = inbox.entries.find(d => d.bot === b.id && !d.archived);
    const next = (state.schedules || []).filter(s => s.bot === b.id && !s.paused && Date.parse(s.next)).sort((x, y) => Date.parse(x.next) - Date.parse(y.next))[0];
    const status = hobStatus(b, state, approvals, sessions, work);
    // A running job shows its own report; a hob in conversation shows its newest one.
    const report = status === "Working" ? active ? progressForWork(state.progress, { job: active.id }) : progressForHob(state.progress, b.id) : undefined;
    const progress = report && progressView(report, serverNow(state));
    // Work handed out in chat has a thread too: the newest open one with a step for this hob.
    const handed = threads.filter(t => t.kind === "chat" && t.open && t.live?.steps.some(step => step.item.recipient === b.id)).sort((x, y) => y.at - x.at)[0];
    return { b, name: b.display_name || b.id, request, ask, review, active, handed, delivery, next, status, progress };
  }).sort((x, y) => STATUS_ORDER.indexOf(x.status) - STATUS_ORDER.indexOf(y.status));
  const rows = teamActivity({ activity: work, deliveries: inbox.entries, waiting: inbox.waiting, approvals: inbox.otherApprovals, bots });
  return <div className="hb-team-page">
    <div className="hb-team-main">
      <header className="hb-team-intro">
        <div className="grow">
          <h1>Your team</h1>
          <p>{teamSummary(people)}</p>
        </div>
        {!state.demo && <Link className="hb-btn" to="/bots/new">Add agent</Link>}
        <button type="button" className="hb-btn primary hb-team-cta" aria-haspopup="dialog" onClick={() => newJob()}>New job</button>
      </header>
      <div className="hb-team-grid">
        {people.map(p => <TeamCard key={p.b.id} {...p} onGive={() => newJob({ bot: p.b.id })} demo={state.demo} approval={p.request && taskRecords.find(t => t.id === p.request!.task)} />)}
        {!people.length && <p className="hb-empty">There are no hobs in this workshop yet.</p>}
      </div>
    </div>
    <aside className="hb-team-activity" aria-labelledby="team-activity">
      <h2 id="team-activity">Activity</h2>
      {rows.length ? <ol>{rows.map(row => <ActivityItem key={row.id} row={row} bots={bots} />)}</ol>
        : <p className="hb-team-quiet">Nothing has happened yet today. Handoffs, deliveries and requests show here.</p>}
    </aside>
  </div>;
}

function JobNumber({ job }: { job: Job }) {
  return job.number ? <span className="hb-team-number">HOB-{job.number}</span> : null;
}

function TeamCard({ b, name, request, ask, review, active, handed, delivery, next, status, progress, demo, approval, onGive }: {
  b: Bot; name: string; request?: Job; ask?: ReturnType<typeof useDesk>["inbox"]["otherApprovals"][number]; review?: Job; active?: Job; handed?: JobThread;
  delivery?: Delivery; next?: Routine; status: HobStatus; progress?: ProgressView; demo: boolean; approval?: ReturnType<typeof useDesk>["taskRecords"][number]; onGive: () => void;
}) {
  const tone = STATUS_TONE[status];
  const chat = `/bots/${encodeURIComponent(b.id)}`;
  const questionId = `request-${b.id}`;
  let body, footer;
  if (request || ask) {
    const copy = requestCopy({ name, job: request, approval: request ? approval : ask, demo });
    const since = request?.created ?? ask?.createdAt;
    body = <>
      <div className="hb-team-work">
        <p className="hb-team-title">{request ? <><JobNumber job={request} />{request.title}</> : ask?.operation?.summary || "Task approval"}</p>
        {since && <p className="hb-team-meta">Paused {age(since).replace("Just now", "just now")}</p>}
      </div>
      <div className="hb-team-permission">
        <p className="hb-team-question" id={questionId}>{copy.heading}</p>
        <p className="hb-team-scope">{copy.detail}</p>
        <RequestActions bot={b.id} name={name} job={request} approval={request ? approval : ask} task={ask?.id} demo={demo} describedBy={questionId}
          fallback={request ? `/jobs/${encodeURIComponent(request.id)}` : `/approvals/${encodeURIComponent(ask!.id)}`} />
      </div>
    </>;
    footer = <Link className="hb-team-link" to={chat}>Message {name}</Link>;
  } else if (review) {
    const copy = requestCopy({ name, job: review });
    // Other work and the last result stay reachable beside the review.
    body = <>
      <div className="hb-team-work"><p className="hb-team-title"><JobNumber job={review} />{review.title}</p></div>
      <div className="hb-team-permission">
        <p className="hb-team-question" id={questionId}>{copy.heading}</p>
        <p className="hb-team-scope">{copy.detail}</p>
        <Link className="hb-btn" to={`/jobs/${encodeURIComponent(review.id)}`} aria-describedby={questionId}>Review what happened</Link>
      </div>
      {active ? <p className="hb-team-meta">Also working on <Link to={`/jobs/${encodeURIComponent(active.id)}`}>{active.title}</Link></p>
        : delivery && <p className="hb-team-meta">Last delivered <Link to={`/inbox/${encodeURIComponent(delivery.id)}`}>{delivery.title}</Link></p>}
    </>;
    footer = <Link className="hb-team-link" to={active ? threadPath(active.id) : chat}>{active ? "Open job thread" : `Message ${name}`}</Link>;
  } else if (status === "Working") {
    // The bar needs a percent from the hob; without a report the card names the work and when it started.
    body = <div className="hb-team-work">
      <p className="hb-team-title">{active ? <><JobNumber job={active} />{active.title}</> : "In a conversation"}{progress?.percent !== undefined && <span className="hb-team-percent">{progress.percent}%</span>}</p>
      <WorkProgress view={progress} label={`${name}'s progress`}
        fallback={active ? `In progress · started ${age(active.created).toLowerCase()}` : "In progress"} />
    </div>;
    const thread = active ?? handed;
    footer = <Link className="hb-team-link" to={thread ? threadPath(thread.id) : chat}>{thread ? "Open job thread" : `Watch ${name} work`}</Link>;
  } else {
    const run = next && nextRunParts(next.next);
    body = <ul className="hb-team-latest">
      {delivery ? <li className="delivered">
        <span className="hb-team-dot" aria-hidden="true" />
        <span className="grow"><span className="hb-team-label">Last delivered</span> <Link className="hb-team-delivery" to={`/inbox/${encodeURIComponent(delivery.id)}`}>{delivery.title}</Link></span>
        <time dateTime={delivery.date}>{listTime(delivery.date)}</time>
      </li> : <li><span className="hb-team-label">{status === "Off duty" ? "Currently off duty." : "Nothing delivered yet."}</span></li>}
      {next && run && <li className="scheduled">
        <time className="hb-team-time" dateTime={next.next}>{run.time}</time>
        <span className="grow">{next.title}</span>
        <span className="hb-team-day">{run.day}</span>
      </li>}
    </ul>;
    footer = status === "Off duty" ? <Link className="hb-btn hb-team-give" to={chat}>Open {name}</Link>
      : <button type="button" className="hb-btn hb-team-give" aria-haspopup="dialog" onClick={onGive}>Give {name} a job</button>;
  }
  return <article className={`hb-team-card ${tone}`} aria-labelledby={`team-${b.id}`}>
    <header className="hb-team-head">
      <span className={`hb-team-portrait ${tone}`} aria-hidden="true"><Portrait bot={b.id} size={44} /></span>
      <div className="grow">
        <h2 id={`team-${b.id}`}><Link to={`/hobs/${encodeURIComponent(b.id)}`}>{name}</Link></h2>
        <p>{hobRole(b)}</p>
      </div>
      <span className={`hb-team-chip ${tone}`}>{status}</span>
    </header>
    {body}
    <div className="hb-team-foot">{footer}</div>
  </article>;
}

function ActivityItem({ row, bots }: { row: ActivityRow; bots: Bot[] }) {
  const name = bots.find(b => b.id === row.bot)?.display_name || row.bot;
  const tag = ACTIVITY_TAG[row.kind];
  return <li className="hb-team-row">
    <time dateTime={new Date(row.at).toISOString()}>{listTime(row.at)}</time>
    <Portrait bot={row.bot} size={24} />
    <div className="grow">
      <p><strong>{name}</strong> {row.text}{row.link && <> <Link to={row.link.to}>{row.link.label}</Link></>}{row.tail}</p>
      {tag && <span className={`hb-team-tag ${tag}`}>{row.kind}</span>}
    </div>
  </li>;
}
