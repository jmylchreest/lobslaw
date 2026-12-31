import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import type { TaskApproval } from "../../api";
import { Disclosure } from "../../components/Motion";
import { Markdown } from "../../components/Markdown";
import { BotSource } from "../../components/SourceContent";
import { TaskEvidence } from "../../components/TaskEvidence";
import { askWhyRequest } from "../../hearth/askWhy";
import { HobPortrait } from "../../hearth/HobPortrait";
import type { Job } from "../../hearth/model";
import { date } from "../../hearth/model";
import { requestCopy } from "../../hearth/presentation";
import { AskWhy, RequestActions } from "../../hearth/requestActions";
import { forget, type Decision } from "../../lib/decisions";
import { moveFocus } from "../../lib/focus";
import { HELD_WHY, useHeldWhileNew } from "../../lib/holdNew";
import { oneLine, reveal, revealProse } from "../../lib/hiddenText";
import { requestSender } from "../../lib/requestList";
import { changedUnder, stateLabels, stateText, taskState, undecided, type Offer } from "../../lib/taskDecision";
import { useTaskDecision } from "../../lib/useTaskDecision";
import { sourceBlocks, sourceSubject } from "../../sourceBlocks";
import { toolDisplayName } from "../../toolNames";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { CodeBlock } from "../../ui/code-block";
import { Field } from "../../ui/field";
import { Meter } from "../../ui/meter";
import "./request-review.css";

export const CHANGED_NOTICE = "This request changed while it was open. Check it again before deciding.";
export const HIDDEN_NOTICE = "The hidden part will run too. Only allow this if you know what it is.";
const MEGABYTE = 1_000_000;
const REDACTED = /\[REDACTED\]|%5BREDACTED%5D/i;

export function money(value: number) {
  if (value > 0 && value < 0.0001) return "under $0.0001";
  return `$${value.toFixed(Math.abs(value * 100 - Math.round(value * 100)) > 1e-9 ? 4 : 2)}`;
}
export function size(bytes: number) {
  if (bytes < 1000) return `${bytes} bytes`;
  const units = ["KB", "MB", "GB"];
  let value = bytes / 1000, unit = 0;
  // Rounding can reach the next unit.
  while (unit < units.length - 1 && Number(value.toFixed(1)) >= 1000) { value /= 1000; unit++; }
  return `${Number(value.toFixed(1))} ${units[unit]}`;
}

/** Whether part of what runs has been blanked out. */
export function hasHiddenParts(operation: TaskApproval["operation"]) {
  if (!operation) return false;
  if (operation.hasHiddenParts) return true;
  return REDACTED.test(JSON.stringify([operation.action, operation.resource, operation.parameters]));
}

/** How a request stands, for a sentence. */
function standing(task: TaskApproval) {
  const state = taskState(task);
  if (state === "waiting") return "It is waiting for you.";
  if (state === "expired") return "It has expired. Nothing more can be decided.";
  if (state === "outcome_unknown") return "Its last step may have run.";
  return `It has been answered and shows as ${stateLabels[state] || state.replaceAll("_", " ")}.`;
}

function accepted(offer: Offer, asked: TaskApproval, now: TaskApproval) {
  const operation = asked.operation, queued = taskState(now) === "ready";
  return {
    once: "Allowed once.",
    operation: "Allowed for the whole job.",
    risk_labels: `Allowed any ${operation?.action} marked ${operation?.labels?.join(", ")} for this job.`,
    budget_extension: queued ? "Added. The job is queued to carry on." : "Added to the limit.",
    deny: "Refused.",
    cancel: "Stopped. Nothing more will be allowed.",
    close: "Closed. It won’t be tried again.",
    recover: "Recovered. It needs a fresh approval before carrying on.",
    restart: queued ? "Queued to start again from the beginning." : "You asked for it to start again.",
  }[offer];
}

/** What is known after an answer that wasn't confirmed. */
export function unconfirmed(decision: Decision, task: TaskApproval, read: boolean, stale?: boolean) {
  const why = decision.message ? ` ${revealProse(decision.message.replace(/[.\s]+$/, ""))}.` : "";
  const first = decision.phase === "refused" ? `Your answer wasn’t taken.${why}`
    : why ? `The server couldn’t confirm your answer.${why}` : "Your answer was sent, but no reply came back.";
  if (!read) return `${first} Checking how it stands…`;
  if (stale) return `${first} It couldn’t be read since, so check again.`;
  const moved = task.revision !== decision.asked.revision;
  if (undecided(task)) return `${first} ${moved ? "It has changed since. Check it again." : "It is unchanged and still waiting."}`;
  return `${first} ${standing(task)}`;
}

export interface RequestReviewProps {
  task: TaskApproval;
  name: string;
  bot?: string;
  /** The job this request pauses, where there is one. */
  job?: Pick<Job, "id" | "title">;
  /** The last check for changes failed. */
  stale?: boolean;
  reload: () => unknown;
  onAccepted: (record: TaskApproval) => void;
  /** Another request waiting on the reader. */
  nextTo?: string;
}

/** One request in full, with every choice it allows. */
export function RequestReview({ task, name, bot, job, stale, reload, onAccepted, nextTo }: RequestReviewProps) {
  const id = useId();
  const heading = useRef<HTMLHeadingElement>(null);
  const said = useRef<HTMLParagraphElement>(null);
  const [changed, setChanged] = useState(false);
  const [checked, setChecked] = useState<string>();
  const seen = useRef(task);
  const form = useTaskDecision(task, { reload, dataUnit: MEGABYTE, onStart: () => { setChanged(false); setChecked(undefined); } });
  const { offers, state, busy, decision } = form;
  const { fresh, guard } = useHeldWhileNew(JSON.stringify([task.id, task.revision, task.state, task.operation]));
  const held = busy || fresh;

  // The answer may have landed while the reader was elsewhere.
  const latest = decision?.record;
  useEffect(() => { if (latest) onAccepted(latest); }, [latest]); // eslint-disable-line react-hooks/exhaustive-deps
  const failure = decision?.phase === "refused" || decision?.phase === "lost" ? decision : undefined;
  // Read it again, as it may have changed under the answer.
  const [reread, setReread] = useState<Decision>();
  useEffect(() => { if (failure) void Promise.resolve(reload()).then(() => setReread(failure)); }, [failure]); // eslint-disable-line react-hooks/exhaustive-deps
  const read = !!failure && reread === failure;
  // A later question, so the old answer no longer speaks for it.
  useEffect(() => {
    if (decision?.phase !== "accepted" || Number(task.revision) <= Number((decision.record ?? decision.asked).revision)) return;
    if (taskState(task) === "waiting" || (taskState(task) === "denied" && decision.offer !== "deny")) forget(task.id);
  }, [task, decision]);
  // Seen here, so leaving the page is the end of it.
  const failed = useRef(false);
  failed.current = read;
  useEffect(() => () => { if (failed.current) forget(task.id); }, [task.id]);

  const own = decision?.phase === "accepted" ? decision.record?.revision : undefined;
  useLayoutEffect(() => {
    // Our own answer is still on its way.
    if (busy || task.revision === seen.current.revision) return;
    const was = seen.current;
    seen.current = task;
    if (changedUnder(was, task, own)) setChanged(true);
  }, [task, busy, own]);
  // Opening a request starts the reader at its name.
  useLayoutEffect(() => moveFocus(null, heading.current), []);
  // The control that was pressed may have gone with the old version.
  const done = decision?.phase === "accepted" && (!decision.record || decision.record.revision === task.revision || !undecided(task)) ? decision : undefined;
  useLayoutEffect(() => { if (done || failure) moveFocus(null, said.current); }, [!!done, !!failure]); // eslint-disable-line react-hooks/exhaustive-deps
  useLayoutEffect(() => { if (changed) moveFocus(null, heading.current); }, [changed, task.revision]);

  async function checkAgain() {
    setChecked(undefined);
    await reload();
    setChecked(task.revision);
  }

  const operation = task.operation;
  const request = task.transcript?.find(message => message.role === "user" && message.content)?.content || "";
  const sender = requestSender(task);
  const summary = operation?.summary ?? "";
  // With no summary, the assignment's own subject says what it is about.
  const words = summary || (sourceBlocks(request).some(block => block.kind === "source") ? sourceSubject(request) : "");
  const parameters = operation?.parameters && Object.keys(operation.parameters).length > 0 ? operation.parameters : undefined;
  const exact = [
    operation?.toolName && `tool: ${oneLine(operation.toolName)}`,
    [operation?.action, operation?.resource].filter(Boolean).map(part => oneLine(part!)).join("  "),
    parameters && reveal(JSON.stringify(parameters, null, 2)),
  ].filter(Boolean).join("\n");
  const hidden = hasHiddenParts(operation);
  const warnHidden = hidden && undecided(task);
  const exposed = !!task.untrustedExposure;
  const unsure = task.receipts?.filter(receipt => receipt.executionStatus === "outcome_unknown") ?? [];
  const title = state === "waiting" ? hidden ? "What will run, with parts hidden" : "Exactly what will run"
    : `${state === "outcome_unknown" ? "The last step you were asked about" : "The requested operation"}${hidden ? ", with parts hidden" : ""}`;
  const spent = task.budgetSpent, limits = task.budgetLimits;
  const calls = [spent?.toolCalls ?? 0, limits?.toolCalls ?? 0] as const;
  const usd = [Number(spent?.spendUsd ?? 0), Number(limits?.spendUsd ?? 0)] as const;
  const egress = [Number(spent?.egressBytes ?? 0), Number(limits?.egressBytes ?? 0)] as const;
  const of = (used: string, limit: number, text: string) => limit > 0 ? `${used} of ${text}` : `${used}, no limit`;
  const extension = offers.includes("budget_extension");
  const describedBy = [words && `${id}-words`, (exposed || warnHidden) && `${id}-warn`, `${id}-held`].filter(Boolean).join(" ");
  const choice = (offer: "once" | "operation" | "risk_labels" | "deny" | "budget_extension", label: string, tone = "") =>
    <Button tone={tone} busy={held} disabled={offer === "budget_extension" && !form.validExtra} describedBy={describedBy} onClick={guard(() => form.decide(offer))}>{label}</Button>;
  const number = (label: string, value: string, set: (value: string) => void, step: string) =>
    <Field label={label}>{field => <input {...field} type="number" min="0" step={step} inputMode={step === "1" ? "numeric" : "decimal"} value={value} onChange={event => set(event.target.value)} />}</Field>;
  const announced = done ? accepted(done.offer, done.asked, task)
    : failure ? unconfirmed(failure, task, read, stale)
    : busy ? "Sending…"
    : changed ? undecided(task) ? CHANGED_NOTICE : `This changed while it was open. ${standing(task)}`
    : "";

  return <div className="hb-request-review">
    <section className="hb-review-card" aria-labelledby={`${id}-title`} aria-busy={busy || undefined}>
      <div className="hb-review-title">
        {bot && <HobPortrait bot={bot} size={40} />}
        <div>
          {state !== "waiting" && <p className="hb-review-state">{stateLabels[state] || state.replaceAll("_", " ")}</p>}
          <h2 id={`${id}-title`} ref={heading} tabIndex={-1}>{name}</h2>
          {task.createdAt && <p className="hb-review-muted">Asked {date(task.createdAt)}</p>}
        </div>
      </div>
      {sender && <p className="hb-review-from"><span>From</span><BotSource id={sender} /><span>Inbox assignment</span></p>}
      {state !== "waiting" && state !== "outcome_unknown" && stateText(task) && <p>{stateText(task)}</p>}
      {state === "outcome_unknown" && <p>The previous action may have run. Closing this won’t undo anything it did.</p>}
      {words && <div className="hb-review-words">
        <p className="hb-review-muted">{summary ? "In the request’s own words" : "The assignment’s subject"}</p>
        <p id={`${id}-words`} className="hb-review-summary">{revealProse(words)}</p>
      </div>}
      {exact && <div className="hb-review-exact">
        <h3>{title}</h3>
        <CodeBlock>{exact}</CodeBlock>
        {unsure.map((receipt, index) => <p key={index}>Marked as unknown: {toolDisplayName(receipt.toolName ?? "")}{receipt.toolName && ` (${oneLine(receipt.toolName)})`}</p>)}
        {hidden && <p className="hb-review-muted">Some passwords and keys may be hidden.</p>}
      </div>}
      <p ref={said} tabIndex={-1} className="hb-review-said" role="status">{announced}</p>
      {read && <div className="hb-review-row">
        <Button onClick={() => void checkAgain()}>Check again</Button>
        <p className="hb-review-muted" role="status">{checked === undefined ? "" : stale ? "Couldn’t check just now." : checked === task.revision ? "Checked just now. It is unchanged." : "Checked just now. It has changed."}</p>
      </div>}
      {(done || failure) && !undecided(task) && <div className="hb-review-row">
        {nextTo ? <ButtonLink tone="primary" to={nextTo}>Next request</ButtonLink> : <ButtonLink tone="primary" to="/">Back to Home</ButtonLink>}
        <ButtonLink to="/approvals">All requests</ButtonLink>
      </div>}
      {(exposed || warnHidden) && <div id={`${id}-warn`} className="hb-review-warning">
        {exposed && <><h3>Check this one</h3><p>This turn read untrusted content.</p></>}
        {warnHidden && <p>{HIDDEN_NOTICE}</p>}
      </div>}
      <span id={`${id}-held`} className="sr-only">{fresh && !busy ? HELD_WHY : ""}</span>
      {state === "waiting" && <fieldset key={extension ? "extension" : "choice"} className="hb-review-decision">
        <legend className="sr-only">Your decision</legend>
        {extension ? <>
          <p>This only adds to the limit. What’s been used still counts.</p>
          <div className="hb-review-extra">
            {number("Extra tool calls", form.calls, form.setCalls, "1")}
            {number("Extra spend, $", form.spend, form.setSpend, "any")}
            {number("Extra data, MB", form.data, form.setData, "any")}
          </div>
          <div className="hb-review-row">
            {choice("budget_extension", "Add it and carry on", "primary")}
            {choice("deny", "No")}
          </div>
        </> : <>
          <div className="hb-review-row">
            {offers.includes("once") && choice("once", "Allow once", "primary")}
            {offers.includes("operation") && choice("operation", "Allow this for the whole job")}
            {choice("deny", "No")}
          </div>
          {offers.includes("operation") && <p className="hb-review-muted">For the whole job means this operation again, even if its details differ.</p>}
          {offers.includes("risk_labels") && <details className="hb-review-more">
            <summary>Allow more than this</summary>
            {choice("risk_labels", `Allow any ${operation!.action} marked ${operation!.labels!.join(", ")} for this job`)}
          </details>}
        </>}
      </fieldset>}
      {state === "outcome_unknown" && <fieldset className="hb-review-decision">
        <legend className="sr-only">Outcome uncertain</legend>
        <p>{task.recoverable
          ? "A saved checkpoint is available. Trying again needs a new approval before it carries on."
          : task.restartable
            ? "Trying again starts from the beginning, using the original inbox assignment."
            : "No recoverable checkpoint is available, so it can’t be tried again."}</p>
        {(offers.includes("recover") || offers.includes("restart")) && <label className="hb-review-ack">
          <input type="checkbox" checked={form.acknowledge} onChange={event => form.setAcknowledge(event.target.checked)} />
          <span>I understand trying again could do it twice.</span>
        </label>}
        <div className="hb-review-row">
          {(offers.includes("recover") || offers.includes("restart")) && <Button tone="primary" busy={held} disabled={!form.acknowledge} describedBy={describedBy} onClick={guard(form.retry)}>Try again</Button>}
          <Button busy={held} describedBy={describedBy} onClick={guard(() => form.cancel("close"))}>Close it, don’t try again</Button>
        </div>
      </fieldset>}
      {offers.includes("cancel") && <div className="hb-review-stop">
        {state === "running" || state === "resuming"
          ? <><p>Stopping allows nothing further. It can’t undo an action already started.</p>
            <Button busy={held} describedBy={`${id}-held`} onClick={guard(() => form.cancel("cancel"))}>Stop the whole job</Button></>
          : <p>Or <Button tone="link" busy={held} describedBy={`${id}-held`} onClick={guard(() => form.cancel("cancel"))}>stop the whole job</Button>. Work already done stays done.</p>}
      </div>}
      {/* Always present, and below the choices so it never moves them. */}
      <p className="hb-review-muted hb-review-stale" role="status">{stale ? "Couldn’t check for changes just now." : ""}</p>
      {bot && <div className="hb-review-row"><AskWhy request={job ? { bot, name, job: job.id } : askWhyRequest({ bot, name, approval: task })} label={`Ask ${name} why`} /></div>}
      {task.result && <div className="hb-review-result"><h3>Result</h3><Markdown>{task.result}</Markdown></div>}
      <div className="hb-review-records">
        <TaskEvidence transcript={task.transcript} receipts={task.receipts} />
        {task.restarts?.map((attempt, index) => <Disclosure key={index} title={`Retry ${index + 1} history`}>
          <p>Restart requested by {attempt.owner} at {attempt.restartedAt}.</p>
          {attempt.result && <Markdown>{attempt.result}</Markdown>}
          <TaskEvidence receipts={attempt.receipts} />
        </Disclosure>)}
        <details className="hb-review-more">
          <summary>Request reference</summary>
          <dl>
            <Reference term="Task ID">{task.id}</Reference>
            {task.parentId && <Reference term="Parent task">{task.parentId}</Reference>}
            {task.sessionId && <Reference term="Conversation">{task.sessionId}</Reference>}
            {task.expiresAt && <Reference term="Authority expires">{date(task.expiresAt)}</Reference>}
          </dl>
        </details>
      </div>
    </section>
    {(spent || limits) && <section className="hb-review-used" aria-labelledby={`${id}-used`}>
      <h2 id={`${id}-used`}>Used so far</h2>
      <Meter label="Tool calls" text={of(String(calls[0]), calls[1], String(calls[1]))} value={calls[0]} max={calls[1]} />
      <Meter label="Spend" text={of(money(usd[0]), usd[1], money(usd[1]))} value={usd[0]} max={usd[1]} />
      <Meter label="Data sent" text={of(size(egress[0]), egress[1], size(egress[1]))} value={egress[0]} max={egress[1]} />
    </section>}
  </div>;
}

function Reference({ term, children }: { term: string; children: ReactNode }) {
  return <div><dt>{term}</dt><dd>{children}</dd></div>;
}

/** The sample workshop's own request, which alone may be answered in one click. */
export function SampleReview({ job, name }: { job: Job; name: string }) {
  const id = useId();
  const copy = requestCopy({ name, job, demo: true });
  const hold = useHeldWhileNew(job.id);
  return <div className="hb-request-review">
    <section className="hb-review-card" aria-labelledby={id}>
      <div className="hb-review-title"><HobPortrait bot={job.bot} size={40} /><h2 id={id}>{copy.heading}</h2></div>
      {job.state === "waiting" ? <>
        <p>{copy.detail}</p>
        <div className="hb-review-row"><RequestActions bot={job.bot} name={name} job={job} demo hold={hold} describedBy={id} fallback={`/jobs/${encodeURIComponent(job.id)}`} /></div>
      </> : <>
        <p>This one has been answered.</p>
        <div className="hb-review-row"><ButtonLink tone="primary" to={`/jobs/${encodeURIComponent(job.id)}`}>See the job</ButtonLink><ButtonLink to="/">Back to Home</ButtonLink></div>
      </>}
    </section>
  </div>;
}
