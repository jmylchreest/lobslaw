import { createContext, use, useCallback, useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { api, type TaskApproval } from "../api";
import { useChatSessions } from "../components/ChatSessions";
import { TaskCard, taskState } from "../routes/TaskApprovals";
import { askWhyRequest, sendAskWhy, type AskWhyRequest } from "./askWhy";
import { HobPortrait } from "./HobPortrait";
import { Icon } from "./Icon";
import type { Job } from "./model";
import { age, isSampleRequest, requestCopy } from "./presentation";

/** Fired after a decision in the drawer, so pollers of task records refresh at once. */
export const TASK_DECIDED = "lobslaw:task-decided";
const undecided = new Set(["waiting", "outcome_unknown"]);
const FOCUSABLE = 'a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])';
const ANSWERED = "answered";
export const CHANGED_NOTICE = "This request changed while it was open. Check it again before deciding.";
/** How long to wait for the page to catch up before giving up on focus. */
const FOCUS_WAIT_MS = 15_000;

/** The task to review, who asked, and the Hearth job it pauses, if any. */
export interface DrawerRequest { task: string; bot: string; heading: string; job?: string }
type SampleAction = "approve" | "deny";
export const SAMPLE_RECEIPT: Record<SampleAction, string> = { approve: "Approved once.", deny: "Denied." };
interface Drawer {
  open: (request: DrawerRequest) => void;
  /** Only the sample workshop's request is answered here; the server refuses it for anything else. */
  decideSample: (job: string, action: SampleAction, from: HTMLElement) => Promise<unknown>;
  /** Posts the question to the hob's own thread and goes there; it never answers the request. */
  askWhy: (request: AskWhyRequest) => void;
  /** "sending" while a question to this hob is on its way, "busy" while the hob is still replying, so one click asks once. */
  asking: (bot: string) => "sending" | "busy" | undefined;
  /** The sample's request stays secondary until the visitor has sent a message, so it never outranks trying the example. */
  quietSample: boolean;
}
const DrawerContext = createContext<Drawer | null>(null);
export const useApprovalDrawer = () => use(DrawerContext);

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

/** Focuses the next request on the same surface, else the Today heading, else the page. */
function focusNext(surface: Element | null) {
  const next = surface?.querySelector<HTMLElement>(".hb-request-actions :is(button, a[href]):not(:disabled)")
    ?? document.querySelector<HTMLElement>(".hb-today-head h2")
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

/** Moves focus on if the control it was handed back to goes away before the reader leaves it. */
function keepPlace(from: HTMLElement) {
  if (from === document.body) return;
  const watch = new MutationObserver(() => {
    if (from.isConnected) return;
    stop();
    focusAfterAnswer(from, null);
  });
  // Removing the control can blur it too, so look once that has finished.
  const left = () => queueMicrotask(() => { if (from.isConnected && document.activeElement !== from) stop(); });
  const stop = () => {
    watch.disconnect();
    from.removeEventListener("blur", left);
  };
  from.addEventListener("blur", left);
  watch.observe(document.body, { childList: true, subtree: true });
}

export function ApprovalDrawerProvider({ decideSample, announce, botName, threadPath, quietSample = false, children }: {
  decideSample: (job: string, action: SampleAction) => Promise<unknown>;
  quietSample?: boolean;
  announce: (text: string) => void;
  botName: (id: string) => string;
  threadPath: (bot: string) => string;
  children: ReactNode;
}) {
  const [request, setRequest] = useState<DrawerRequest & { opener: HTMLElement | null }>();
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
  const handedBack = useRef<Element | null>(null);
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
      return !now?.matches(FOCUSABLE) || now === handedBack.current || now.contains(asker);
    };
    const before = new Set((latest.current[bot]?.messages ?? []).map(message => message.id));
    if (here.current !== path) navigate(path);
    void Promise.race([sendAskWhy(send, asked), focusQuestion(before, () => here.current === pathTo.current(bot), free)]).finally(() => {
      inFlight.current.delete(bot);
      setSending(new Set(inFlight.current));
    });
  }, [navigate, send, threadPath]);
  const asking = useCallback((bot: string) => sending.has(bot) ? "sending" as const : sessions[bot]?.busy ? "busy" as const : undefined, [sending, sessions]);
  const open = useCallback((next: DrawerRequest) => setRequest({ ...next, opener: document.activeElement as HTMLElement | null }), []);
  const answer = useCallback((job: string, action: SampleAction, from: HTMLElement) => {
    const surface = from.closest("aside, main");
    return answerSample({ decide: () => decideSample(job, action), announce, moveFocus: () => focusAfterAnswer(from, surface) }, action);
  }, [decideSample, announce]);
  const opener = request?.opener;
  const close = (answered: boolean) => {
    setRequest(undefined);
    const main = document.getElementById("hearth-main");
    // An answered request takes its button with it, so focus the page.
    if (answered || !opener?.isConnected) main?.focus();
    // It takes focus unless the Today sheet is still open under the drawer.
    if (main && document.activeElement === main) return;
    if (!opener?.isConnected) return focusNext(null);
    handedBack.current = opener;
    opener.focus();
    keepPlace(opener);
  };
  return <DrawerContext value={{ open, decideSample: answer, askWhy, asking, quietSample }}>
    {children}
    {request && <ApprovalDrawer key={request.task} request={request} botName={botName} onClose={close} />}
  </DrawerContext>;
}

/** What the drawer's Ask why sends: the job, when the request pauses a Hearth job of the asking hob, else the task's quoted operation. */
export const drawerAsk = (request: DrawerRequest, bot: string, name: string, task: TaskApproval): AskWhyRequest =>
  request.job && bot === request.bot ? { bot, name, job: request.job } : askWhyRequest({ bot, name, approval: task });

/** After a refused decision, fetch the record again so the drawer shows what is current, and say if it changed. */
export async function recheck(load: () => Promise<TaskApproval | undefined>, seen?: TaskApproval) {
  const latest = await load();
  return latest && seen && latest.revision !== seen.revision ? CHANGED_NOTICE : "";
}

// One task's review beside the page, reusing the task page's decision UI; the asker comes from the loaded record.
export function ApprovalDrawer({ request, botName, onClose, initial }: {
  request: DrawerRequest; botName: (id: string) => string; onClose: (answered: boolean) => void; initial?: TaskApproval;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const [task, setTask] = useState<TaskApproval | undefined>(initial);
  const [error, setError] = useState(false);
  const [notice, setNotice] = useState("");
  const asked = useRef<boolean | undefined>(initial ? undecided.has(taskState(initial)) : undefined);
  const load = useCallback(async () => {
    try {
      const { record } = await api.taskApproval(request.task);
      setError(false);
      setTask(record);
      return record;
    } catch {
      setError(true);
    }
  }, [request.task]);
  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (!element.open) element.showModal();
    element.querySelector<HTMLElement>(`[id="${CSS.escape(titleId)}"]`)?.focus();
    return () => { if (element.open) element.close(); };
  }, [titleId]);
  useEffect(() => {
    if (initial) return;
    void load().then(record => { if (record) asked.current = undecided.has(taskState(record)); });
  }, [initial, load]);
  const finished = useRef(false);
  const finish = (answered: boolean) => {
    if (finished.current) return;
    finished.current = true;
    onClose(answered);
  };
  // TaskCard reloads after every action; once a request it was opened for is answered, the drawer has done its job.
  const reload = async () => {
    setNotice("");
    const record = await load();
    window.dispatchEvent(new Event(TASK_DECIDED));
    if (!dialog.current?.open || !record || !asked.current || undecided.has(taskState(record))) return;
    dialog.current.close(ANSWERED);
    // The close event comes later; focus must not wait for it.
    finish(true);
  };
  const close = () => dialog.current?.close();
  // A modal dialog lets Tab leave for the browser's own controls after the last button; keep it cycling inside.
  const wrapTab = (event: KeyboardEvent<HTMLDialogElement>) => {
    if (event.key !== "Tab") return;
    const controls = [...event.currentTarget.querySelectorAll<HTMLElement>(FOCUSABLE)].filter(el => !el.matches(":disabled"));
    const edge = event.shiftKey ? controls[0] : controls.at(-1);
    if (!edge || (document.activeElement !== edge && event.currentTarget.contains(document.activeElement))) return;
    event.preventDefault();
    (event.shiftKey ? controls.at(-1) : controls[0])?.focus();
  };
  const bot = task ? (task.actor.startsWith("bot:") ? task.actor.slice(4) : undefined) : request.bot;
  const name = bot ? botName(bot) : task!.actor.replace(/^user:/, "");
  const heading = task ? requestCopy({ name, approval: task }).heading : request.heading;
  return <dialog ref={dialog} className="hb-drawer" aria-labelledby={titleId} aria-busy={!task && !error} onClose={event => finish(event.currentTarget.returnValue === ANSWERED)}
    onKeyDown={wrapTab} onClick={event => { if (event.target === event.currentTarget) close(); }}>
    <div className="hb-drawer-in">
      <header className="hb-drawer-head">
        {bot && <HobPortrait bot={bot} size={32} />}
        <div className="grow">
          <h2 id={titleId} tabIndex={-1}>{heading}</h2>
          <p>{name} asks permission{task?.createdAt && <> · <time dateTime={task.createdAt}>{age(task.createdAt)}</time></>}</p>
        </div>
        <button type="button" className="hb-icon-btn" aria-label="Close" onClick={close}><Icon name="close" size={18} /></button>
      </header>
      <div className="hb-drawer-body">
        {notice && <p className="hb-drawer-notice" role="status">{notice}</p>}
        {task ? <TaskCard task={task} reload={reload} actorName={name} onError={() => void recheck(load, task).then(setNotice)} />
          : error ? <div className="hb-drawer-error" role="alert"><p>Couldn’t load this request.</p><button type="button" className="hb-btn sm" onClick={() => void load()}>Try again</button></div>
          : <div className="hb-today-skeleton" aria-hidden="true"><i /><i /><i /></div>}
      </div>
      {task && bot && <footer className="hb-drawer-foot">
        <AskWhy request={drawerAsk(request, bot, name, task)} label={`Ask ${name} why`} ghost onAsk={close} />
      </footer>}
    </div>
  </dialog>;
}

/** Ask the hob why: posts a question to its thread through the drawer's provider, and can't approve or deny anything. */
function AskWhy({ request, label, describedBy, ghost, onAsk }: { request: AskWhyRequest; label: string; describedBy?: string; ghost?: boolean; onAsk?: () => void }) {
  const drawer = useApprovalDrawer();
  if (!drawer) return null;
  const state = drawer.asking(request.bot);
  return <button type="button" className={`hb-btn hb-ask-why${ghost ? " ghost" : ""}`} aria-describedby={describedBy} aria-busy={state ? true : undefined} disabled={!!state}
    onClick={() => { onAsk?.(); drawer.askWhy(request); }}>
    {/* Both labels hold the width, so the row can't reflow and put another button under a second click. */}
    <span className="hb-label-swap"><span className={state === "sending" ? "off" : undefined}>{label}</span><span className={state === "sending" ? undefined : "off"}>Asking…</span></span>
  </button>;
}

/** The action a pending request offers wherever it shows: one click for the sample workshop, the review drawer for a real task, else its page; each with Ask why. */
export function RequestActions({ bot, name, job, approval, task, demo, describedBy, fallback, namedAsk }: {
  bot: string;
  name: string;
  job?: Pick<Job, "id" | "bot" | "title" | "state" | "task">;
  approval?: TaskApproval;
  task?: string;
  demo?: boolean;
  describedBy?: string;
  fallback: string;
  /** Name the hob on Ask why, where the card around it doesn't. */
  namedAsk?: boolean;
}) {
  const drawer = useApprovalDrawer();
  // Only a hob can be asked in a thread; a request from a person or another actor gets no Ask why.
  const ask = (!approval || approval.actor.startsWith("bot:")) && <AskWhy request={askWhyRequest({ bot, name, job, approval, task: task ?? approval?.id ?? job?.task, demo })} label={namedAsk ? `Ask ${name} why` : "Ask why"} describedBy={describedBy} />;
  const [pending, setPending] = useState<SampleAction>();
  const [failed, setFailed] = useState("");
  const taskId = task ?? (job?.task && !isSampleRequest(job, demo) ? job.task : undefined);
  if (drawer && job && isSampleRequest(job, demo)) {
    const decide = (action: SampleAction, from: HTMLElement) => {
      setPending(action);
      setFailed("");
      drawer.decideSample(job.id, action, from).catch((error: Error) => setFailed(error.message)).finally(() => setPending(undefined));
    };
    return <div className="hb-request-actions">
      <button type="button" className={drawer.quietSample ? "hb-btn" : "hb-btn primary"} aria-describedby={describedBy} aria-busy={pending === "approve" || undefined} disabled={!!pending} onClick={event => decide("approve", event.currentTarget)}>
        {pending === "approve" ? "Approving…" : "Approve once"}
      </button>
      <button type="button" className="hb-btn" aria-describedby={describedBy} aria-busy={pending === "deny" || undefined} disabled={!!pending} onClick={event => decide("deny", event.currentTarget)}>
        {pending === "deny" ? "Denying…" : "Deny"}
      </button>
      {ask}
      {failed && <p className="hb-inline-error" role="alert">{failed}</p>}
    </div>;
  }
  if (drawer && taskId) {
    const heading = requestCopy({ name, job, approval, demo }).heading;
    return <div className="hb-request-actions">
      <button type="button" className="hb-btn primary" aria-haspopup="dialog" aria-describedby={describedBy}
        onClick={() => drawer.open({ task: taskId, bot, heading, job: job && job.task === taskId && job.bot === bot ? job.id : undefined })}>Review</button>
      {ask}
    </div>;
  }
  return <div className="hb-request-actions"><Link className="hb-btn primary" to={fallback} aria-describedby={describedBy}>Review</Link></div>;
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
  return <div className="msg hb-request" data-request={task ?? job?.id}>
    <HobPortrait bot={bot} size={32} />
    <section className="grow" aria-labelledby={`${id}-q`}>
      <div className="from">{name}<span className="hb-request-context">{context}</span><time dateTime={new Date(at).toISOString()}>{new Date(at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" })}</time></div>
      <h3 id={`${id}-q`} className="hb-request-question">{copy.heading}</h3>
      <div className="hb-request-strip">
        <p id={`${id}-d`}>{copy.detail}</p>
        <RequestActions bot={bot} name={name} job={job} approval={approval} task={task} demo={demo} describedBy={`${id}-q`} namedAsk
          fallback={task ? `/approvals/${encodeURIComponent(task)}` : `/jobs/${encodeURIComponent(job?.id ?? "")}`} />
      </div>
    </section>
  </div>;
}
