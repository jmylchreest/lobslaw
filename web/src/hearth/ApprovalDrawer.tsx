import { createContext, use, useCallback, useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { api, type TaskApproval } from "../api";
import { TaskCard, taskState } from "../routes/TaskApprovals";
import { HobPortrait } from "./HobPortrait";
import { Icon } from "./Icon";
import type { Job } from "./model";
import { age, isSampleRequest, requestCopy } from "./presentation";

/** Fired after a decision in the drawer, so pollers of task records refresh at once. */
export const TASK_DECIDED = "lobslaw:task-decided";
const undecided = new Set(["waiting", "outcome_unknown"]);
const FOCUSABLE = 'a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])';
/** Frames to wait for an answered request's card to leave the page before moving focus on. */
const REMOVAL_FRAMES = 30;
export const CHANGED_NOTICE = "This request changed while it was open. Check it again before deciding.";

export interface DrawerRequest { task: string; bot: string; heading: string }
type SampleAction = "approve" | "deny";
export const SAMPLE_RECEIPT: Record<SampleAction, string> = { approve: "Approved once.", deny: "Denied." };
interface Drawer {
  open: (request: DrawerRequest) => void;
  /** Only the sample workshop's request is answered here; the server refuses it for anything else. */
  decideSample: (job: string, action: SampleAction, from: HTMLElement) => Promise<unknown>;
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

/** Where focus goes when the control that had it was answered away: the next request on the same surface, else the Today heading, else the page. */
function focusAfterAnswer(from: HTMLElement, surface: Element | null, frame = 0) {
  if (from.isConnected && frame < REMOVAL_FRAMES) {
    requestAnimationFrame(() => focusAfterAnswer(from, surface, frame + 1));
    return;
  }
  if (from.isConnected) return;
  const next = surface?.querySelector<HTMLElement>(".hb-request-actions :is(button, a[href]):not(:disabled)")
    ?? document.querySelector<HTMLElement>(".hb-today-head h2")
    ?? document.getElementById("hearth-main");
  next?.focus();
}

export function ApprovalDrawerProvider({ decideSample, announce, botName, children }: {
  decideSample: (job: string, action: SampleAction) => Promise<unknown>;
  announce: (text: string) => void;
  botName: (id: string) => string;
  children: ReactNode;
}) {
  const [request, setRequest] = useState<DrawerRequest>();
  const opener = useRef<Element | null>(null);
  const open = useCallback((next: DrawerRequest) => {
    opener.current = document.activeElement;
    setRequest(next);
  }, []);
  const answer = useCallback((job: string, action: SampleAction, from: HTMLElement) => {
    const surface = from.closest("aside, main");
    return answerSample({ decide: () => decideSample(job, action), announce, moveFocus: () => focusAfterAnswer(from, surface) }, action);
  }, [decideSample, announce]);
  const close = () => {
    setRequest(undefined);
    // Back to the control that opened it; if the request was answered and that control went, to the page.
    const target = opener.current instanceof HTMLElement && opener.current.isConnected ? opener.current : document.getElementById("hearth-main");
    target?.focus();
  };
  return <DrawerContext value={{ open, decideSample: answer }}>
    {children}
    {request && <ApprovalDrawer key={request.task} request={request} botName={botName} onClose={close} />}
  </DrawerContext>;
}

/** After a refused decision, fetch the record again so the drawer shows what is current, and say if it changed. */
export async function recheck(load: () => Promise<TaskApproval | undefined>, seen?: TaskApproval) {
  const latest = await load();
  return latest && seen && latest.revision !== seen.revision ? CHANGED_NOTICE : "";
}

// One task's review beside the page, reusing the task page's decision UI; the asker comes from the loaded record.
export function ApprovalDrawer({ request, botName, onClose, initial }: {
  request: DrawerRequest; botName: (id: string) => string; onClose: () => void; initial?: TaskApproval;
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
  // TaskCard reloads after every action; once a request it was opened for is answered, the drawer has done its job.
  const reload = async () => {
    setNotice("");
    const record = await load();
    window.dispatchEvent(new Event(TASK_DECIDED));
    if (record && asked.current && !undecided.has(taskState(record))) dialog.current?.close();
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
  return <dialog ref={dialog} className="hb-drawer" aria-labelledby={titleId} aria-busy={!task && !error} onClose={onClose}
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
    </div>
  </dialog>;
}

/** The action a pending request offers wherever it shows: one click for the sample workshop, the review drawer for a real task, else its page. */
export function RequestActions({ bot, name, job, approval, task, demo, describedBy, fallback }: {
  bot: string;
  name: string;
  job?: Pick<Job, "id" | "title" | "state" | "task">;
  approval?: TaskApproval;
  task?: string;
  demo?: boolean;
  describedBy?: string;
  fallback: string;
}) {
  const drawer = useApprovalDrawer();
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
      <button type="button" className="hb-btn primary" aria-describedby={describedBy} aria-busy={pending === "approve" || undefined} disabled={!!pending} onClick={event => decide("approve", event.currentTarget)}>
        {pending === "approve" ? "Approving…" : "Approve once"}
      </button>
      <button type="button" className="hb-btn" aria-describedby={describedBy} aria-busy={pending === "deny" || undefined} disabled={!!pending} onClick={event => decide("deny", event.currentTarget)}>
        {pending === "deny" ? "Denying…" : "Deny"}
      </button>
      {failed && <p className="hb-inline-error" role="alert">{failed}</p>}
    </div>;
  }
  if (drawer && taskId) {
    const heading = requestCopy({ name, job, approval, demo }).heading;
    return <div className="hb-request-actions">
      <button type="button" className="hb-btn primary" aria-haspopup="dialog" aria-describedby={describedBy}
        onClick={() => drawer.open({ task: taskId, bot, heading })}>Review</button>
    </div>;
  }
  return <div className="hb-request-actions"><Link className="hb-btn primary" to={fallback} aria-describedby={describedBy}>Review</Link></div>;
}

/** A hob's pending request, shown in its own conversation. */
export function PendingRequestCard({ bot, name, job, approval, demo, at }: {
  bot: string; name: string; job?: Job; approval?: TaskApproval; demo?: boolean; at: number;
}) {
  const id = useId();
  const copy = requestCopy({ name, job, approval, demo });
  const task = approval?.id ?? (job?.task && !isSampleRequest(job, demo) ? job.task : undefined);
  return <div className="msg hb-request" data-request={task ?? job?.id}>
    <HobPortrait bot={bot} size={32} />
    <section className="grow" aria-labelledby={`${id}-q`}>
      <div className="from">{name}<span className="hb-request-context">asks permission</span><time dateTime={new Date(at).toISOString()}>{new Date(at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" })}</time></div>
      <h3 id={`${id}-q`} className="hb-request-question">{copy.heading}</h3>
      <div className="hb-request-strip">
        <p id={`${id}-d`}>{copy.detail}</p>
        <RequestActions bot={bot} name={name} job={job} approval={approval} task={task} demo={demo} describedBy={`${id}-q`}
          fallback={task ? `/approvals/${encodeURIComponent(task)}` : `/jobs/${encodeURIComponent(job?.id ?? "")}`} />
      </div>
    </section>
  </div>;
}
