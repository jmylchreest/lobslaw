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
import { moveFocus } from "../../lib/focus";
import { changedUnder, stateLabels, stateText, undecided, type Offer } from "../../lib/taskDecision";
import { useTaskDecision } from "../../lib/useTaskDecision";
import { inboxBotId, sourceBlocks, sourceSubject } from "../../sourceBlocks";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { CodeBlock, oneLine, reveal } from "../../ui/code-block";
import { Field } from "../../ui/field";
import { Meter } from "../../ui/meter";
import "./request-review.css";

export const CHANGED_NOTICE = "This request changed while it was open. Check it again before deciding.";
/** Long enough that a press aimed at the old version isn't taken. */
const SETTLE_MS = 1000;
const MEGABYTE = 1_000_000;

const money = (value: number) => `$${value.toFixed(Math.abs(value * 100 - Math.round(value * 100)) > 1e-9 ? 4 : 2)}`;
function size(bytes: number) {
  if (bytes < 1000) return `${bytes} bytes`;
  const [unit, name] = bytes < MEGABYTE ? [1000, "KB"] : bytes < 1000 * MEGABYTE ? [MEGABYTE, "MB"] : [1000 * MEGABYTE, "GB"];
  return `${Number((bytes / (unit as number)).toFixed(1))} ${name}`;
}

function accepted(offer: Offer, task: TaskApproval) {
  const operation = task.operation;
  return {
    once: "Allowed once.",
    operation: "Allowed for the whole job.",
    risk_labels: `Allowed any ${operation?.action} marked ${operation?.labels?.join(", ")} for this job.`,
    budget_extension: "Added. The job is queued to carry on.",
    deny: "Refused.",
    cancel: "Stopped. Nothing more will be allowed.",
    close: "Closed. It won’t be tried again.",
    recover: "Recovered. It needs a fresh approval before carrying on.",
    restart: "Queued to start again from the beginning.",
  }[offer];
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
  const [done, setDone] = useState<{ offer: Offer; revision: string; asked: TaskApproval }>();
  const [changed, setChanged] = useState(false);
  const [settling, setSettling] = useState(false);
  const seen = useRef(task);
  const own = useRef<string>(undefined);
  const decision = useTaskDecision(task, {
    reload, unheld: true, dataUnit: MEGABYTE,
    onStart: () => { setChanged(false); setDone(undefined); },
    onRefused: reload,
    onAccepted: (record, offer) => {
      own.current = record.revision;
      // The worker may move it on before the next read.
      seen.current = record;
      setDone({ offer, revision: record.revision, asked: task });
      onAccepted(record);
    },
  });
  const { offers, state, busy, error } = decision;

  useLayoutEffect(() => {
    // Our own answer is still on its way.
    if (busy || task.revision === seen.current.revision) return;
    const was = seen.current;
    seen.current = task;
    if (!changedUnder(was, task, own.current)) return;
    setDone(undefined);
    setChanged(true);
    setSettling(true);
  }, [task, busy]);
  useEffect(() => {
    if (!settling) return;
    const timer = setTimeout(() => setSettling(false), SETTLE_MS);
    return () => clearTimeout(timer);
  }, [settling, task.revision]);
  // Opening a request starts the reader at its name.
  useLayoutEffect(() => moveFocus(null, heading.current), []);
  // The control that was pressed may have gone with the old version.
  const answered = done && (done.revision === task.revision || !undecided(task));
  useLayoutEffect(() => { if (answered) moveFocus(null, said.current); }, [answered]);
  useLayoutEffect(() => { if (changed) moveFocus(null, heading.current); }, [changed, task.revision]);

  const operation = task.operation;
  const request = task.transcript?.find(message => message.role === "user" && message.content)?.content || "";
  const origin = sourceBlocks(request).find(block => block.kind === "source" && inboxBotId(block.source));
  const sender = origin?.kind === "source" ? inboxBotId(origin.source) : null;
  const summary = operation?.summary ?? "";
  const title = sourceSubject(summary || request) || (task.coordinatorConversation ? "Conversation" : "Assigned work");
  const parameters = operation?.parameters && Object.keys(operation.parameters).length > 0 ? operation.parameters : undefined;
  const exact = [
    [operation?.action, operation?.resource].filter(Boolean).map(part => oneLine(part!)).join("  "),
    parameters && reveal(JSON.stringify(parameters, null, 2)),
  ].filter(Boolean).join("\n");
  const exposure = task.untrustedExposure
    ? operation?.action === "tool:exposed_turn" && summary ? summary : "This turn read untrusted content."
    : undefined;
  const spent = task.budgetSpent, limits = task.budgetLimits;
  const calls = [spent?.toolCalls ?? 0, limits?.toolCalls ?? 0] as const;
  const usd = [Number(spent?.spendUsd ?? 0), Number(limits?.spendUsd ?? 0)] as const;
  const egress = [Number(spent?.egressBytes ?? 0), Number(limits?.egressBytes ?? 0)] as const;
  const of = (used: string, limit: number, text: string) => limit > 0 ? `${used} of ${text}` : `${used}, no limit`;
  const held = busy || settling;
  const extension = offers.includes("budget_extension");
  const choice = (offer: "once" | "operation" | "risk_labels" | "deny" | "budget_extension", label: string, tone = "") =>
    <Button tone={tone} busy={held} disabled={offer === "budget_extension" && !decision.validExtra} describedBy={`${id}-title`} onClick={() => decision.decide(offer)}>{label}</Button>;
  const number = (label: string, value: string, set: (value: string) => void, step: string) =>
    <Field label={label}>{field => <input {...field} type="number" min="0" step={step} inputMode={step === "1" ? "numeric" : "decimal"} value={value} onChange={event => set(event.target.value)} />}</Field>;

  return <div className="hb-request-review">
    {exposure && <section className="hb-review-warning" aria-labelledby={`${id}-check`}>
      <h2 id={`${id}-check`}>Check this one</h2>
      <p>{exposure}</p>
    </section>}
    <section className="hb-review-card" aria-labelledby={`${id}-title`} aria-busy={busy || undefined}>
      <div className="hb-review-title">
        {bot && <HobPortrait bot={bot} size={40} />}
        <div>
          {state !== "waiting" && <p className="hb-review-state">{stateLabels[state] || state.replaceAll("_", " ")}</p>}
          <h2 id={`${id}-title`} ref={heading} tabIndex={-1}>{title}</h2>
        </div>
      </div>
      {sender && <p className="hb-review-from"><span>From</span><BotSource id={sender} /><span>Inbox assignment</span></p>}
      {state !== "waiting" && state !== "outcome_unknown" && stateText(task) && <p>{stateText(task)}</p>}
      {state === "outcome_unknown" && <p>The previous action may have run. Closing this won’t undo anything it did.</p>}
      {summary && summary !== title && summary !== exposure && <p className="hb-review-summary">{reveal(summary)}</p>}
      {exact && <div className="hb-review-exact">
        <h3>{state === "waiting" ? "Exactly what will run" : state === "outcome_unknown" ? "What may have run" : "The requested operation"}</h3>
        <CodeBlock>{exact}</CodeBlock>
        {parameters && <p className="hb-review-muted">Passwords and keys are hidden.</p>}
      </div>}
      {stale && <p className="hb-review-muted" role="status">Couldn’t check for changes just now.</p>}
      {/* Always present, so what happens is announced. */}
      <p ref={said} tabIndex={-1} className="hb-review-said" role="status">
        {answered ? accepted(done.offer, done.asked) : changed ? CHANGED_NOTICE : busy ? "Sending…" : ""}
      </p>
      {error && <div className="hb-review-error" role="alert">
        <p>{error.message}</p>
        <Button onClick={() => void reload()}>Check again</Button>
      </div>}
      {answered && !undecided(task) && <div className="hb-review-row">
        {nextTo ? <ButtonLink tone="primary" to={nextTo}>Next request</ButtonLink> : <ButtonLink tone="primary" to="/">Back to Home</ButtonLink>}
        <ButtonLink to="/approvals">All requests</ButtonLink>
      </div>}
      {state === "waiting" && <fieldset className="hb-review-decision">
        <legend className="sr-only">Your decision</legend>
        {extension ? <>
          <p>This only adds to the limit. What’s been used still counts.</p>
          <div className="hb-review-extra">
            {number("Extra tool calls", decision.calls, decision.setCalls, "1")}
            {number("Extra spend, $", decision.spend, decision.setSpend, "any")}
            {number("Extra data, MB", decision.data, decision.setData, "any")}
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
          <input type="checkbox" checked={decision.acknowledge} onChange={event => decision.setAcknowledge(event.target.checked)} />
          <span>I understand trying again could do it twice.</span>
        </label>}
        <div className="hb-review-row">
          {(offers.includes("recover") || offers.includes("restart")) && <Button tone="primary" busy={held} disabled={!decision.acknowledge} describedBy={`${id}-title`} onClick={decision.retry}>Try again</Button>}
          <Button busy={held} describedBy={`${id}-title`} onClick={() => decision.cancel("close")}>Close it, don’t try again</Button>
        </div>
      </fieldset>}
      {offers.includes("cancel") && <div className="hb-review-stop">
        {state === "running" || state === "resuming"
          ? <><p>Stopping allows nothing further. It can’t undo an action already started.</p>
            <Button busy={held} onClick={() => decision.cancel("cancel")}>Stop the whole job</Button></>
          : <p>Or <Button tone="link" busy={held} onClick={() => decision.cancel("cancel")}>stop the whole job</Button>. Work already done stays done.</p>}
      </div>}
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
            {task.createdAt && <Reference term="Asked">{date(task.createdAt)}</Reference>}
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
  return <div className="hb-request-review">
    <section className="hb-review-card" aria-labelledby={id}>
      <div className="hb-review-title"><HobPortrait bot={job.bot} size={40} /><h2 id={id}>{copy.heading}</h2></div>
      {job.state === "waiting" ? <>
        <p>{copy.detail}</p>
        <div className="hb-review-row"><RequestActions bot={job.bot} name={name} job={job} demo describedBy={id} fallback={`/jobs/${encodeURIComponent(job.id)}`} /></div>
      </> : <>
        <p>This one has been answered.</p>
        <div className="hb-review-row"><ButtonLink tone="primary" to={`/jobs/${encodeURIComponent(job.id)}`}>See the job</ButtonLink><ButtonLink to="/">Back to Home</ButtonLink></div>
      </>}
    </section>
  </div>;
}
