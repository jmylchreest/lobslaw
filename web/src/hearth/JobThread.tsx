import { AnswerReceipt, QuestionCard } from "../components/QuestionCard";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Link, useParams } from "react-router-dom";
import { Markdown } from "../components/Markdown";
import { useBotChat } from "../components/ChatSessions";
import { Composer } from "../components/Composer";
import { useStoredConversation } from "../routes/BotRoom";
import { PendingRequestCard } from "./ApprovalDrawer";
import { Portrait, useDesk } from "./Hearth";
import type { MessageFile } from "../uploads";
import { chatRequests, chatWorkEntries, hearthJobEntries, safeTitle, sendReply, threadLabel, threadName, threadPath, threadOrder, type JobThread, type ThreadEntry } from "./jobThreads";
import { botName, deliveryKind, deliveryTag, fileKilobytes, listTime, plainText } from "./presentation";
import { personName } from "./WorkspaceIdentity";

/** One job in a list of threads: its number coloured by state, its title, and the state and request count in words. */
function ThreadRow({ thread, current }: { thread: JobThread; current?: boolean }) {
  const requests = thread.needs ? `, ${thread.needs} ${thread.needs === 1 ? "request" : "requests"}` : "";
  const label = threadLabel(thread);
  return <Link to={threadPath(thread.id)} className={`hb-thread-row ${thread.tone}${current ? " active" : ""}`} aria-current={current ? "page" : undefined}>
    {label && <span className="hb-thread-number">{label}</span>}
    <span className="hb-thread-title"><bdi dir="auto">{thread.title}</bdi></span>
    <span className="sr-only">, {thread.state}{requests}</span>
    {thread.needs > 0 && <span className="hb-count" aria-hidden="true">{thread.needs}</span>}
  </Link>;
}

/** The channel list's Job threads group: the rows it was given, then All jobs. */
export function JobThreadRows({ threads, current, labelId }: { threads: readonly JobThread[]; current?: string; labelId: string }) {
  return <div className="hb-thread-group" role="group" aria-labelledby={labelId}>
    <div className="hb-eyebrow" id={labelId}>Job threads</div>
    {threads.map(thread => <ThreadRow key={thread.id} thread={thread} current={thread.id === current} />)}
    <Link className="hb-channel-link" to="/threads">All jobs</Link>
  </div>;
}

/** Every job the workshop holds, open ones first. */
export function AllJobs() {
  const { threads } = useDesk();
  const open = threads.filter(t => t.open).sort(threadOrder), done = threads.filter(t => !t.open).sort(threadOrder);
  return <section className="hb-page hb-all-jobs" aria-labelledby="all-jobs-title">
    <h1 id="all-jobs-title">All jobs</h1>
    {!threads.length && <p className="hb-empty">No jobs yet. Ask in the main chat, or start one from Schedules.</p>}
    {([["Open", open], ["Finished", done]] as const).map(([heading, list]) => list.length > 0 && <section key={heading} aria-labelledby={`all-jobs-${heading}`}>
      <h2 id={`all-jobs-${heading}`} className="hb-eyebrow">{heading}</h2>
      <ul className="hb-thread-index">{list.map(thread => <li key={thread.id}><ThreadRow thread={thread} /></li>)}</ul>
    </section>)}
  </section>;
}

/** A job's thread: what was asked, who took it, progress, any request waiting on you, deliveries and your messages about it. */
export function JobThreadView() {
  const { threadId = "" } = useParams();
  const { threads } = useDesk();
  const thread = threads.find(t => t.id === threadId);
  if (!thread) return <div className="hb-page"><h1>Job not found</h1><p>This job isn’t in the workshop now.</p><Link className="hb-btn primary" to="/threads">All jobs</Link></div>;
  return <ThreadRoom key={thread.id} thread={thread} />;
}

/** A thread and its composer; the Board's dock passes its own head in place of the page header. */
export function ThreadRoom({ thread, head }: { thread: JobThread; head?: ReactNode }) {
  const { state, bots, taskRecords, user, coordinator } = useDesk();
  const { session, send, stop, history, showsReplies } = useBotChat(thread.bot);
  useStoredConversation(thread.bot, history);
  const [draft, setDraft] = useState("");
  const pane = useRef<HTMLDivElement>(null);
  const name = botName(bots, thread.bot);
  const label = threadLabel(thread);
  const called = threadName(thread);
  const deliveries = state.deliveries ?? [];
  const entries = thread.job
    ? hearthJobEntries({ job: thread.job, deliveries, progress: state.progress, approvals: taskRecords, messages: session.messages, demo: state.demo })
    : chatWorkEntries({ live: thread.live!, deliveries, progress: state.progress, request: chatRequests(session.messages).get(thread.id) });
  const ours = new Set(entries.flatMap(entry => entry.kind === "said" && entry.from === "me" ? [entry.reply?.id ?? entry.message?.id.replace(/^message-/, "")] : []));
  const answering = session.busy && !!session.turnId && ours.has(session.turnId);
  // Between Send and the turn's first poll the session is busy with a turn whose ID it doesn't know yet.
  const [sending, setSending] = useState(false);
  const elsewhere = session.busy && !answering && !sending;
  const chat = thread.bot === coordinator?.id ? "/" : `/bots/${encodeURIComponent(thread.bot)}`;
  const last = entries.at(-1)?.key;
  useLayoutEffect(() => {
    const el = pane.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [last, entries.length, answering, session.ask?.id]);
  const reply = (ids: string[], files: MessageFile[]) => {
    setSending(true);
    void sendReply(send, thread, draft.trim(), name, ids, files).finally(() => setSending(false));
    setDraft("");
  };
  const you = personName(user) || "You";
  const busy = elsewhere ? `${name} is busy. You can reply when it finishes.` : undefined;
  // Phones hide the composer's hint, so there the line above the box says who is busy instead.
  const context = <p className={`hb-thread-context${busy ? " busy" : ""}`}>
    {busy && <span className="hb-thread-busy">{busy}</span>}
    <span className="hb-thread-route">{thread.kind === "job" ? `${name} gets this job’s request and latest step with your message.` : <>Goes to your chat with {name}. <Link to="/">Open chat</Link></>}</span>
  </p>;
  return <div className="hb-conversation">
    <div className="chat hb-room hb-job-thread">
      {head ?? <header className="room-head">
        <Portrait bot={thread.bot} size={24} />
        <div className="grow">
          <div className="room-nm">{label && <span className={`hb-thread-id ${thread.tone}`}>{label}</span>}<h1><bdi dir="auto">{thread.title}</bdi></h1></div>
          <div className="meta">{name} · {thread.state.replace(/^./, c => c.toUpperCase())}</div>
        </div>
        {thread.job && <div className="room-actions"><Link className="hb-btn hb-head-btn" to={`/jobs/${encodeURIComponent(thread.job.id)}`}>Work record</Link></div>}
      </header>}
      <div ref={element => { pane.current = element; return showsReplies(element); }} className="thread" tabIndex={0} aria-label={`${called} thread`}>
        <div className="thread-in">
          <div className="col gap-lg">
            {entries.map(entry => <Entry key={entry.key} entry={entry} thread={thread} name={name} label={called} you={you} />)}
            {answering && session.ask?.question ? <QuestionCard key={session.ask.id} question={session.ask.question} bot={thread.bot} /> : session.ask ? <div className="msg" role="status"><Portrait bot={thread.bot} size={32} /><div className="grow"><div className="from">{name}</div><p className="txt hb-thread-quiet"><Link to={chat}>{name} {session.ask.question ? "needs your input in chat" : "needs you to confirm in its chat"}</Link></p></div></div>
              : answering && <div className="msg" aria-busy="true"><Portrait bot={thread.bot} size={32} state="working" /><div className="grow"><div className="from">{name}</div><p className="txt hb-thread-quiet">Replying…</p></div></div>}
          </div>
        </div>
      </div>
      <div className="composer-reveal">
        <Composer conversation={`bot:${thread.bot}`} draft={draft} onChange={setDraft} onSend={reply} busy={session.busy} onStop={answering ? () => stop(thread.bot) : undefined}
          busyHint={busy}
          label={`Message ${name} about this job`} placeholder={`Message ${name} about this job`} context={context} docked={<></>} />
      </div>
    </div>
  </div>;
}

function When({ at }: { at: number }) {
  return at > 1 ? <time dateTime={new Date(at).toISOString()}>{listTime(at)}</time> : null;
}

function Entry({ entry, thread, name, label, you }: { entry: ThreadEntry; thread: JobThread; name: string; label: string; you: string }) {
  const { bots, state } = useDesk();
  switch (entry.kind) {
    case "request":
      return <div className="msg me">
        <span className="hb-you" aria-hidden="true">{you.slice(0, 1)}</span>
        <div className="grow"><div className="from">{you}<span className="hb-request-context">asked</span><When at={entry.at} /></div>
          {entry.text ? <p className="txt hb-thread-text">{entry.text}</p> : <p className="txt hb-thread-quiet">Your request is in <Link to="/">the main chat</Link>.</p>}</div>
      </div>;
    case "step": {
      const hob = botName(bots, entry.bot);
      const words = { assigned: "took this job", handed: "started", finished: "finished", stopped: "stopped", failed: "could not finish", denied: "stopped, permission denied" }[entry.event];
      return <p className="hb-thread-event"><strong>{hob}</strong> {words}{entry.title && <> <bdi dir="auto">{entry.title}</bdi></>}<When at={entry.at} /></p>;
    }
    case "progress":
      return <div className="msg">
        <Portrait bot={entry.entry.bot} size={32} />
        <div className="grow"><div className="from">{botName(bots, entry.entry.bot)}<span className="hb-request-context">in <bdi dir="auto">{label}</bdi></span><When at={entry.at} /></div>
          <p className="txt"><bdi>{entry.entry.step}</bdi>{entry.entry.percent !== undefined && <span className="hb-thread-percent"> {entry.entry.percent}%</span>}</p></div>
      </div>;
    case "permission":
      return <PendingRequestCard bot={entry.bot} name={botName(bots, entry.bot)} job={entry.job} approval={entry.approval} demo={state.demo} at={entry.at} context={<>in <bdi dir="auto">{label}</bdi></>} />;
    case "delivery": {
      const d = entry.delivery;
      const files = state.artifacts?.find(a => a.id === d.artifact)?.versions.find(v => v.number === d.version)?.files;
      const size = files?.reduce((sum, file) => sum + file.size, 0);
      return <div className="msg">
        <Portrait bot={d.bot} size={32} />
        <div className="grow"><div className="from">{botName(bots, d.bot)}<span className="hb-request-context">{deliveryKind(d).verb}</span><When at={entry.at} /></div>
          {!d.artifact && d.text && <p className="txt hb-thread-text">{plainText(d.text).replace(/\n{3,}/g, "\n\n")}</p>}
          <Link className="hb-thread-file" to={`/inbox/${encodeURIComponent(d.id)}`}>
            <span className="hb-file-tag">{deliveryTag(files)}</span><bdi className="hb-thread-file-name" dir="auto">{safeTitle(d.title)}</bdi>{size ? <span className="hb-thread-file-size">{fileKilobytes(size)} KB</span> : null}
          </Link></div>
      </div>;
    }
    case "said":
      if (entry.from === "me") return <div className="msg me" data-message-id={entry.message?.id}>
        <span className="hb-you" aria-hidden="true">{you.slice(0, 1)}</span>
        <div className="grow"><div className="from">{you}<When at={entry.at} /></div>
          {entry.message ? <p className="txt hb-thread-text">{entry.message.text}<AnswerReceipt question={entry.message.clarification} /></p> : <p className="txt hb-thread-quiet">This message is in <Link to={`/bots/${encodeURIComponent(thread.bot)}`}>your chat with {name}</Link>.</p>}</div>
      </div>;
      return <div className="msg" data-message-id={entry.message?.id}>
        <Portrait bot={thread.bot} size={32} />
        <div className="grow"><div className="from">{name}{entry.message && !entry.message.id.startsWith("stored-") && <When at={entry.message.at} />}</div>
          <div className="txt"><Markdown>{entry.message?.text ?? ""}</Markdown></div></div>
      </div>;
  }
}
