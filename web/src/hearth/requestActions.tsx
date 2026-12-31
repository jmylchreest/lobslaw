import { createContext, use, useCallback, useId, useRef, useState, type MouseEvent, type ReactNode } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import type { TaskApproval } from "../api";
import { useChatSessions } from "../components/ChatSessions";
import { HELD_WHY, type useHeldWhileNew } from "../lib/holdNew";
import { Message, MessageBody } from "../ui/message";
import { askWhyRequest, sendAskWhy, type AskWhyRequest } from "./askWhy";
import { HobPortrait } from "./HobPortrait";
import type { Job } from "./model";
import { isSampleRequest, requestCopy } from "./presentation";

const FOCUSABLE = 'a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])';
/** How long to wait for the page to catch up before giving up on focus. */
const FOCUS_WAIT_MS = 15_000;

type SampleAction = "approve" | "deny";
export const SAMPLE_RECEIPT: Record<SampleAction, string> = { approve: "Approved once.", deny: "Denied." };
interface Asking {
  /** Only the sample workshop's request is answered here; the server refuses it for anything else. */
  decideSample: (job: string, action: SampleAction, from: HTMLElement) => Promise<unknown>;
  /** Posts the question to the hob's own thread and goes there; it never answers the request. */
  askWhy: (request: AskWhyRequest) => void;
  /** "sending" while a question to this hob is on its way, "busy" while the hob is still replying, so one click asks once. */
  asking: (bot: string) => "sending" | "busy" | undefined;
  /** The sample's request stays secondary until the visitor has sent a message, so it never outranks trying the example. */
  quietSample: boolean;
}
const RequestContext = createContext<Asking | null>(null);
const useRequestContext = () => use(RequestContext);

/** Answers the sample's request, says so, then moves focus on once the answered card has gone. */
export async function answerSample({ decide, announce, moveFocus }: {
  decide: () => Promise<unknown>; announce: (text: string) => void; moveFocus: () => void;
}, action: SampleAction) {
  await decide();
  announce(SAMPLE_RECEIPT[action]);
  moveFocus();
}

/** Focuses the reader's new message in the open thread once it shows, so the question is what the reader lands on. */
function focusQuestion(before: Set<string>, onThread: () => boolean, free: () => boolean, deadline = Date.now() + FOCUS_WAIT_MS) {
  return new Promise<void>(resolve => {
    const look = () => {
      const added = onThread() ? [...document.querySelectorAll<HTMLElement>('.thread .msg.me[data-message-id^="message-"]')].find(el => !before.has(el.dataset.messageId ?? "")) : undefined;
      if (added) {
        // Whoever has since taken focus keeps it.
        if (!free()) return resolve();
        added.tabIndex = -1;
        added.focus();
        return resolve();
      }
      if (Date.now() > deadline) return resolve();
      requestAnimationFrame(look);
    };
    look();
  });
}

/** Focuses the next request on the same surface, else the page. */
function focusNext(surface: Element | null) {
  const next = surface?.querySelector<HTMLElement>(".hb-request-actions:not([data-no-autofocus]) :is(button, a[href]):not(:disabled)")
    ?? document.getElementById("hearth-main");
  next?.focus();
}

/** Moves focus on once the control that had it was answered away. */
function focusAfterAnswer(from: HTMLElement, surface: Element | null, deadline = Date.now() + FOCUS_WAIT_MS) {
  // Someone who has moved on keeps their place.
  if (document.activeElement && document.activeElement !== document.body && document.activeElement !== from) return;
  if (from.isConnected) {
    if (Date.now() < deadline) requestAnimationFrame(() => focusAfterAnswer(from, surface, deadline));
    return;
  }
  focusNext(surface);
}

export function RequestActionsProvider({ decideSample, announce, threadPath, quietSample = false, children }: {
  decideSample: (job: string, action: SampleAction) => Promise<unknown>;
  quietSample?: boolean;
  announce: (text: string) => void;
  threadPath: (bot: string) => string;
  children: ReactNode;
}) {
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const here = useRef(pathname);
  here.current = pathname;
  const { sessions, send } = useChatSessions();
  const latest = useRef(sessions);
  latest.current = sessions;
  const inFlight = useRef(new Set<string>());
  const pathTo = useRef(threadPath);
  pathTo.current = threadPath;
  const [sending, setSending] = useState<ReadonlySet<string>>(new Set());
  const askWhy = useCallback((asked: AskWhyRequest) => {
    const { bot } = asked;
    if (inFlight.current.has(bot) || latest.current[bot]?.busy) return;
    inFlight.current.add(bot);
    setSending(new Set(inFlight.current));
    const path = threadPath(bot);
    const asker = document.activeElement;
    // Free unless someone has moved to another control since.
    const free = () => {
      const now = document.activeElement;
      return !now?.matches(FOCUSABLE) || now.contains(asker);
    };
    const before = new Set((latest.current[bot]?.messages ?? []).map(message => message.id));
    if (here.current !== path) navigate(path);
    void Promise.race([sendAskWhy(send, asked), focusQuestion(before, () => here.current === pathTo.current(bot), free)]).finally(() => {
      inFlight.current.delete(bot);
      setSending(new Set(inFlight.current));
    });
  }, [navigate, send, threadPath]);
  const asking = useCallback((bot: string) => sending.has(bot) ? "sending" as const : sessions[bot]?.busy ? "busy" as const : undefined, [sending, sessions]);
  const answer = useCallback((job: string, action: SampleAction, from: HTMLElement) => {
    const surface = from.closest("aside, main");
    return answerSample({ decide: () => decideSample(job, action), announce, moveFocus: () => focusAfterAnswer(from, surface) }, action);
  }, [decideSample, announce]);
  return <RequestContext value={{ decideSample: answer, askWhy, asking, quietSample }}>{children}</RequestContext>;
}

/** Ask the hob why: posts a question to its thread, and can't approve or deny anything. */
export function AskWhy({ request, label, describedBy }: { request: AskWhyRequest; label: string; describedBy?: string }) {
  const context = useRequestContext();
  if (!context) return null;
  const state = context.asking(request.bot);
  return <button type="button" className="hb-btn hb-ask-why" aria-describedby={describedBy} aria-busy={state ? true : undefined} disabled={!!state}
    onClick={() => context.askWhy(request)}>
    {/* Both labels hold the width, so the row can't reflow and put another button under a second click. */}
    <span className="hb-label-swap"><span className={state === "sending" ? "off" : undefined}>{label}</span><span className={state === "sending" ? undefined : "off"}>Asking…</span></span>
  </button>;
}

/** One click in the sample workshop; a real request only links to its page. */
export function RequestActions({ bot, name, job, approval, task, demo, hold, describedBy, fallback, namedAsk }: {
  bot: string;
  name: string;
  job?: Pick<Job, "id" | "bot" | "title" | "state" | "task">;
  approval?: TaskApproval;
  task?: string;
  demo?: boolean;
  /** Just shown, so the sample's choices ignore presses. */
  hold?: ReturnType<typeof useHeldWhileNew>;
  describedBy?: string;
  fallback: string;
  /** Name the hob on Ask why, where the card around it doesn't. */
  namedAsk?: boolean;
}) {
  const context = useRequestContext();
  const why = useId();
  const { pathname } = useLocation();
  // Only a hob can be asked in a thread; a request from a person or another actor gets no Ask why.
  const ask = (!approval || approval.actor.startsWith("bot:")) && <AskWhy request={askWhyRequest({ bot, name, job, approval, task: task ?? approval?.id ?? job?.task, demo })} label={namedAsk ? `Ask ${name} why` : "Ask why"} describedBy={describedBy} />;
  const [pending, setPending] = useState<SampleAction>();
  const [failed, setFailed] = useState("");
  const taskId = task ?? (job?.task && !isSampleRequest(job, demo) ? job.task : undefined);
  if (context && job && isSampleRequest(job, demo)) {
    const held = hold?.fresh;
    const guard = hold?.guard ?? (<T,>(act: T) => act);
    const described = [describedBy, held && why].filter(Boolean).join(" ") || undefined;
    const decide = (action: SampleAction, from: HTMLElement) => {
      setPending(action);
      setFailed("");
      context.decideSample(job.id, action, from).catch((error: Error) => setFailed(error.message)).finally(() => setPending(undefined));
    };
    return <div className="hb-request-actions" data-no-autofocus>
      <button type="button" className={context.quietSample ? "hb-btn" : "hb-btn primary"} aria-disabled={held || undefined} aria-describedby={described} aria-busy={pending === "approve" || undefined} disabled={!!pending} onClick={guard((event: MouseEvent<HTMLButtonElement>) => decide("approve", event.currentTarget))}>
        {pending === "approve" ? "Approving…" : "Approve once"}
      </button>
      <button type="button" className="hb-btn" aria-disabled={held || undefined} aria-describedby={described} aria-busy={pending === "deny" || undefined} disabled={!!pending} onClick={guard((event: MouseEvent<HTMLButtonElement>) => decide("deny", event.currentTarget))}>
        {pending === "deny" ? "Denying…" : "Deny"}
      </button>
      {held && <span id={why} className="sr-only">{HELD_WHY}</span>}
      {ask}
      {failed && <p className="hb-inline-error" role="alert">{failed}</p>}
    </div>;
  }
  const real = context && taskId;
  const to = real ? `/approvals/${encodeURIComponent(taskId)}` : fallback;
  return <div className="hb-request-actions">
    {/* The request already open needs no link to itself. */}
    {to !== pathname && <Link className="hb-btn primary" to={to} aria-describedby={describedBy}>Review</Link>}
    {real && ask}
  </div>;
}

/** A hob's pending request, shown in its own conversation. */
export function PendingRequestCard({ bot, name, job, approval, demo, at, context = "asks permission" }: {
  bot: string; name: string; job?: Job; approval?: TaskApproval; demo?: boolean; at: number;
  /** What follows the hob's name, for example the job the request belongs to. */
  context?: ReactNode;
}) {
  const id = useId();
  const copy = requestCopy({ name, job, approval, demo });
  const task = approval?.id ?? (job?.task && !isSampleRequest(job, demo) ? job.task : undefined);
  return <Message className="hb-request" data-request={task ?? job?.id}>
    <HobPortrait bot={bot} size={32} />
    <MessageBody section aria-labelledby={`${id}-q`} name={name} note={context}
      time={<time dateTime={new Date(at).toISOString()}>{new Date(at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" })}</time>}>
      <h3 id={`${id}-q`} className="hb-request-question">{copy.heading}</h3>
      <div className="hb-request-strip">
        <p id={`${id}-d`}>{copy.detail}</p>
        <RequestActions bot={bot} name={name} job={job} approval={approval} task={task} demo={demo} describedBy={`${id}-q`} namedAsk
          fallback={task ? `/approvals/${encodeURIComponent(task)}` : `/jobs/${encodeURIComponent(job?.id ?? "")}`} />
      </div>
    </MessageBody>
  </Message>;
}
