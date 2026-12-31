import { useImperativeHandle, useLayoutEffect, useRef, useState, type Ref } from "react";
import { Link } from "react-router-dom";
import { UNCONFIRMED_SEND, useBotChat } from "../../components/ChatSessions";
import { Composer } from "../../components/Composer";
import { Markdown } from "../../components/Markdown";
import { PendingRequestCard } from "../../hearth/requestActions";
import { HobPortrait } from "../../hearth/HobPortrait";
import { sendReply, threadDraftKey, threadName, type JobThread, type ThreadEntry } from "../../hearth/jobThreads";
import { listTime } from "../../hearth/presentation";
import { moveFocus } from "../../lib/focus";
import { threadEntries, type JobSources } from "../../lib/jobView";
import { useStoredConversation } from "../../routes/BotRoom";
import { Initial, Message, MessageBody } from "../../ui/message";
import type { MessageFile } from "../../uploads";
import "./job-conversation.css";

export interface JobConversationHandle { message: () => void; request: () => void }

type Props = JobSources & {
  ref?: Ref<JobConversationHandle>; thread: JobThread; name: string; you: string; lead?: string; botName: (id: string) => string;
  /** What started the job, when nobody asked for it just then. */
  startedBy?: string;
  /** False when this workshop can't open the hob's chat. */
  reachable?: boolean;
};

/** What was said about one job, any request waiting, and a box to reply. */
export function JobConversation({ ref, thread, name, you, lead, botName, startedBy, reachable = true, ...sources }: Props) {
  const { session, send, stop, history, aside, showsReplies } = useBotChat(thread.bot);
  useStoredConversation(thread.bot, history);
  const key = threadDraftKey(thread);
  const { text: draft = "", refused, unsure } = session.asides?.[key] ?? {};
  const root = useRef<HTMLElement>(null);
  const pane = useRef<HTMLDivElement>(null);
  const entries = threadEntries(thread, sources, session.messages).filter(entry => entry.kind === "request" || entry.kind === "permission" || entry.kind === "said");
  const ours = new Set(entries.flatMap(entry => entry.kind === "said" && entry.from === "me" ? [entry.reply?.id ?? entry.message?.id.replace(/^message-/, "")] : []));
  const answering = session.busy && !!session.turnId && ours.has(session.turnId);
  // Between Send and the turn's first poll the session is busy with a turn whose ID it doesn't know yet.
  const [sending, setSending] = useState(false);
  const elsewhere = session.busy && !answering && !sending;
  const chat = `/bots/${encodeURIComponent(thread.bot)}`;
  const last = entries.at(-1)?.key;
  useLayoutEffect(() => {
    const el = pane.current;
    if (!el) return;
    el.scrollTop = el.scrollHeight;
    // A tall card shows from its top, not its buttons.
    const newest = el.querySelector(".col")?.lastElementChild;
    if (newest) el.scrollTop -= Math.max(0, el.getBoundingClientRect().top - newest.getBoundingClientRect().top);
  }, [last, entries.length, answering]);
  useImperativeHandle(ref, () => ({
    message: () => {
      const box = root.current?.querySelector("textarea");
      box?.scrollIntoView({ block: "center" });
      box?.focus({ preventScroll: true });
    },
    request: () => {
      const card = root.current?.querySelector(".hb-request");
      card?.scrollIntoView({ block: "center" });
      moveFocus(document.activeElement, card?.querySelector<HTMLElement>("button, a[href]"));
    },
  }), []);
  const reply = (ids: string[], files: MessageFile[]) => {
    setSending(true);
    void sendReply(send, thread, draft.trim(), name, ids, files).finally(() => setSending(false));
  };
  const busy = elsewhere ? `${name} is busy. You can reply when it finishes.` : undefined;
  // The composer's hint is hidden here, so this line says who is busy.
  // A main chat send in doubt isn't something the hob said.
  const failed = !answering && session.turnId && ours.has(session.turnId) && session.error?.message !== UNCONFIRMED_SEND ? session.error : null;
  const context = <p className={`hb-thread-context${busy ? " busy" : ""}`}>
    {refused && <span className="hb-thread-refused" role="alert">Not sent. {refused}</span>}
    {unsure && <span className="hb-thread-refused" role="alert">{UNCONFIRMED_SEND}</span>}
    {busy && <span className="hb-thread-busy">{busy}</span>}
    <span className="hb-thread-route">{thread.kind === "job" ? `${name} gets this job’s request and latest step with your message.` : <>Goes to your chat with {name}. {reachable && <Link to={chat}>Open chat</Link>}</>}</span>
  </p>;
  return <section ref={root} className="hb-job-talk hb-bubbles" aria-label={`Messages with ${name}`}>
    <header className="hb-job-talk-head">
      <HobPortrait bot={thread.bot} size={44} />
      <div><h2>{name}</h2><p>About this job</p></div>
    </header>
    <div className="chat hb-room">
      <div ref={element => { pane.current = element; return showsReplies(element); }} className="thread" tabIndex={0} aria-label={`${threadName(thread)} thread`}>
        <div className="thread-in">
          <div className="col gap-lg">
            {entries.map(entry => <Entry key={entry.key} entry={entry} thread={thread} name={name} you={you} lead={lead} botName={botName} demo={sources.demo} startedBy={startedBy} reachable={reachable} />)}
            {failed && <Message role="status"><HobPortrait bot={thread.bot} size={32} /><MessageBody name={name}><p className="txt hb-thread-quiet">{failed.message}</p></MessageBody></Message>}
            {session.ask ? <Message role="status"><HobPortrait bot={thread.bot} size={32} /><MessageBody name={name}><p className="txt hb-thread-quiet"><Link to={chat}>{name} needs you to confirm in its chat</Link></p></MessageBody></Message>
              : answering && <Message aria-busy="true"><HobPortrait bot={thread.bot} size={32} state="working" /><MessageBody name={name}><p className="txt hb-thread-quiet">Replying…</p></MessageBody></Message>}
          </div>
        </div>
      </div>
      <div className="composer-reveal">
        <Composer conversation={key} draft={draft} onChange={text => aside(thread.bot, key, text)} onSend={reply} busy={session.busy} onStop={answering ? () => stop(thread.bot) : undefined}
          busyHint={busy}
          label={`Message ${name} about this job`} placeholder={`Message ${name} about this job`} context={context} docked={<></>} />
      </div>
    </div>
  </section>;
}

function When({ at }: { at: number }) {
  return at > 1 ? <time dateTime={new Date(at).toISOString()}>{listTime(at)}</time> : null;
}

function Entry({ entry, thread, name, you, lead, botName, demo, startedBy, reachable }: { entry: ThreadEntry; thread: JobThread; name: string; you: string; lead?: string; botName: (id: string) => string; demo?: boolean; startedBy?: string; reachable: boolean }) {
  if (entry.kind === "permission") {
    return <PendingRequestCard bot={entry.bot} name={botName(entry.bot)} job={entry.job} approval={entry.approval} demo={demo} at={entry.at} context="asks permission" />;
  }
  if (entry.kind === "request") {
    const who = startedBy ?? you;
    return <Message mine={!startedBy}>
      <Initial name={who} />
      <MessageBody name={who} note={startedBy ? "started this" : "asked"} time={<When at={entry.at} />}>
        {entry.text ? <p className="txt hb-thread-text">{entry.text}</p> : <p className="txt hb-thread-quiet">Your request is in <Link to={`/bots/${encodeURIComponent(lead ?? thread.bot)}`}>the main chat</Link>.</p>}
      </MessageBody>
    </Message>;
  }
  if (entry.kind !== "said") return null;
  if (entry.from === "me") {
    return <Message mine data-message-id={entry.message?.id}>
      <Initial name={you} />
      <MessageBody name={you} time={<When at={entry.at} />}>
        {entry.message ? <p className="txt hb-thread-text">{entry.message.text}</p> : <p className="txt hb-thread-quiet">This message is in {reachable ? <Link to={`/bots/${encodeURIComponent(thread.bot)}`}>your chat with {name}</Link> : <>your chat with {name}</>}.</p>}
      </MessageBody>
    </Message>;
  }
  return <Message data-message-id={entry.message?.id}>
    <HobPortrait bot={thread.bot} size={32} />
    <MessageBody name={name} time={entry.message && !entry.message.id.startsWith("stored-") && <When at={entry.message.at} />}>
      <div className="txt"><Markdown under={2}>{entry.message?.text ?? ""}</Markdown></div>
    </MessageBody>
  </Message>;
}
