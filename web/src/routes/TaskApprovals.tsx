import { personName } from "../lib/personName";
import { useEffect, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { api, type TaskApproval } from "../api";
import { Empty, Err, Spinner, useLoad } from "../components/ui";
import { TaskEvidence } from "../components/TaskEvidence";
import { Disclosure, StateText, StatusMark } from "../components/Motion";
import { Markdown } from "../components/Markdown";
import { Mascot } from "../components/Mascot";
import { BotSource } from "../components/SourceContent";
import { oneLine, reveal, revealProse } from "../lib/hiddenText";
import { HELD_WHY, useHeldWhileNew } from "../lib/holdNew";
import { emptyTitle, requestSender, requestTitle, type RequestFilter } from "../lib/requestList";
import { hasHiddenParts, HIDDEN_NOTICE, stateLabels, stateText, taskCategory, undecided } from "../lib/taskDecision";
import { useTaskDecision } from "../lib/useTaskDecision";

const refreshIntervalMS = 5000;
export function TaskApprovals() {
  const { taskId } = useParams();
  const [after, setAfter] = useState("");
  const [filter, setFilter] = useState("all");
  const { data: session } = useLoad(api.session);
  const { data: bots } = useLoad(() => api.listBots());
  const personOf = (id: string | undefined) => personName(id, session?.user_id, session?.display_name, bots ?? []);
  const { data, loading, error, reload } = useLoad<{ records?: TaskApproval[]; nextAfterId?: string }>(
    () => taskId ? api.taskApproval(taskId).then(({ record }) => ({ records: [record] })) : api.taskApprovals(after), [after, taskId]);
  useEffect(() => {
    const timer = setInterval(reload, refreshIntervalMS);
    return () => clearInterval(timer);
  }, [reload]);
  const records = (data?.records ?? []).filter((task) => !taskId || task.id === taskId);
  const visible = records.filter((task) => taskId || filter === "all" || taskCategory(task) === filter);
  const names = new Map((bots ?? []).map((bot) => [bot.id, bot.display_name || bot.id]));
  return <div className="wrap tasks-page">
    {taskId && <Link className="back-link" to="/approvals">← All tasks</Link>}
    <div className="head">
      <div className="grow"><h1>{taskId ? "Task details" : "Task approvals"}</h1><p className="sub">{taskId ? "The request, its current progress, and the recorded outcome." : "See what is running, what needs a decision, and what has finished."}</p></div>
      <button className="btn" disabled={loading} onClick={() => { setAfter(""); void reload(); }}>Refresh</button>
    </div>
    {!taskId && <div className="chips task-filters" aria-label="Filter tasks">
      {[["all", "All"], ["needs", "Needs you"], ["active", "In progress"], ["finished", "Finished"]].map(([key, label]) => <button key={key} className={`chip${filter === key ? " on" : ""}`} aria-pressed={filter === key} onClick={() => setFilter(key)}>
        {label}<span className="filter-count">{key === "all" ? records.length : records.filter((task) => taskCategory(task) === key).length}</span>
      </button>)}
    </div>}
    {error && <Err error={error} />}
    {loading && !data && <Spinner />}
    {!error && data && !visible.length && <Empty title={emptyTitle(filter as RequestFilter, !!(after || data.nextAfterId), "tasks")} hint="Assigned work appears here with its progress, result, and any decisions it needs." />}
    {!error && visible.map((task) => <TaskCard key={task.id} task={task} reload={reload} compact={!taskId} personOf={personOf} actorName={task.actor.startsWith("bot:") ? names.get(task.actor.slice(4)) : personOf(task.actor)} />)}
    {data?.nextAfterId && <div className="task-pagination"><span className="meta">Showing tasks from this page</span><button className="btn" onClick={() => setAfter(data.nextAfterId!)}>Next page</button></div>}
    <p className="tasks-footnote">Approving lets this task carry on. You'll see the result when it finishes.</p>
  </div>;
}

export function TaskCard({
  task,
  reload,
  compact = false,
  actorName,
  personOf = personName,
}: {
  task: TaskApproval;
  reload: () => void | Promise<void>;
  compact?: boolean;
  actorName?: string;
  personOf?: typeof personName;
}) {
  const { state, offers, busy, decision, acknowledge, setAcknowledge, calls, setCalls, spend, setSpend, data: bytes, setData: setBytes, validExtra, decide, retry, cancel } = useTaskDecision(task, { reload });
  const operation = task.operation;
  const hidden = hasHiddenParts(operation);
  const name = actorName || (task.actor.startsWith("bot:") ? task.actor.slice(4) : personName(task.actor));
  const sender = requestSender(task);
  const title = revealProse(requestTitle(task));
  const { fresh, guard: when, box } = useHeldWhileNew(JSON.stringify([task.id, task.revision, task.state, operation]));
  // An error speaks only for the version that was answered.
  const failure = (decision?.phase === "refused" || decision?.phase === "lost") && decision.asked.revision === task.revision ? decision : undefined;
  // Held choices stay focusable and ignore presses.
  const pause = { "aria-disabled": fresh || undefined, "aria-describedby": fresh ? `${task.id}-held` : undefined };
  return (
    <section className={`task-card ${state}${compact ? " compact" : ""}`} aria-label={`Task ${task.id}`}>
      <header className="task-card-head">
        <div className="grow">
          <div className="task-actor">
            {task.actor.startsWith("bot:") && (
              <Mascot
                id={task.actor.slice(4)}
                size={24}
                waiting={state === "waiting"}
                working={["running", "resuming"].includes(state)}
              />
            )}
            <span>{name}</span>
            {task.coordinatorConversation && <span className="meta">Conversation</span>}
          </div>
          <h2 className="task-title">{title}</h2>
        </div>
        <span className={`task-state-badge ${state}`}>
          <StatusMark status={state} className="task-state-mark" />
          <StateText value={state}>{stateLabels[state] || state.replaceAll("_", " ")}</StateText>
        </span>
      </header>
      {sender && (
        <div className="task-origin">
          <span className="source-caption">From</span>
          <BotSource id={sender} />
          <span className="source-kind">Inbox assignment</span>
        </div>
      )}
      {task.untrustedExposure && (
        <section className="task-section">
          <h3 className="lbl">Exposed turn</h3>
          <p className="task-help">{operation?.action === "tool:exposed_turn" && operation.summary ? revealProse(operation.summary) : "This turn read untrusted content."}</p>
        </section>
      )}
      {stateText(task) && <p className="task-help">{stateText(task)}</p>}
      {(operation?.action || operation?.resource) && (
        <section className="task-section">
          <h3 className="lbl">Requested operation</h3>
          <pre className="task-operation">
            {oneLine(operation.action ?? "")} {oneLine(operation.resource ?? "")}
          </pre>
          {operation.parameters && Object.keys(operation.parameters).length > 0 && <>
            <h3 className="lbl">Effective parameters</h3>
            <pre className="task-operation">{reveal(JSON.stringify(operation.parameters, null, 2))}</pre>
          </>}
          {hidden && <p className="meta">Some passwords and keys may be hidden.</p>}
        </section>
      )}
      {(task.budgetSpent || task.budgetLimits) && (
        <section className="task-section">
          <h3 className="lbl">Budget used</h3>
          <div className="budget-grid">
            <Budget
              label="Tool calls"
              spent={task.budgetSpent?.toolCalls ?? 0}
              limit={task.budgetLimits?.toolCalls ?? 0}
            />
            <Budget
              label="Spend (USD)"
              spent={task.budgetSpent?.spendUsd ?? 0}
              limit={task.budgetLimits?.spendUsd ?? 0}
              prefix="$"
            />
            <Budget
              label="Egress (bytes)"
              spent={task.budgetSpent?.egressBytes ?? "0"}
              limit={task.budgetLimits?.egressBytes ?? "0"}
            />
          </div>
          <p className="meta">A zero limit means uncapped. Consumption is retained when adding allowance.</p>
        </section>
      )}
      {task.result && (
        <section className="task-section task-result">
          <h3 className="lbl">{compact ? "Result preview" : "Result"}</h3>
          <Markdown>{task.result}</Markdown>
        </section>
      )}
      <TaskEvidence transcript={task.transcript} receipts={task.receipts} />
      {task.restarts?.map((attempt, index) => (
        <Disclosure key={index} title={`Retry ${index + 1} history`}>
          <p>Restart requested by {personOf(attempt.owner)} at {attempt.restartedAt}.</p>
          {attempt.result && <Markdown>{attempt.result}</Markdown>}
          <TaskEvidence receipts={attempt.receipts} />
        </Disclosure>
      ))}
      {failure && (
        <>
          <Err error={new Error(failure.message ?? "No reply came back, so it isn’t known whether your answer was taken.")} />
          <button className="btn" onClick={reload}>
            Reload current task state
          </button>
        </>
      )}
      <span id={`${task.id}-held`} className="sr-only">{fresh ? HELD_WHY : ""}</span>
      {hidden && undecided(task) && <p className="task-help">{HIDDEN_NOTICE}</p>}
      <div ref={box}>
      {state === "waiting" && (
        <fieldset className="task-decision" disabled={busy}>
          <legend>Your decision</legend>
          {offers.includes("budget_extension") ? (
            <>
              <p>Additional allowance only; existing consumption is retained. Zero adds nothing.</p>
              <div className="budget-grid">
                <label className="field">
                  Extra calls{" "}
                  <input
                    className="in"
                    type="number"
                    min="0"
                    step="1"
                    value={calls}
                    onChange={(e) => setCalls(e.target.value)}
                  />
                </label>
                <label className="field">
                  Extra USD{" "}
                  <input
                    className="in"
                    type="number"
                    min="0"
                    step="any"
                    value={spend}
                    onChange={(e) => setSpend(e.target.value)}
                  />
                </label>
                <label className="field">
                  Extra egress bytes{" "}
                  <input
                    className="in"
                    type="number"
                    min="0"
                    step="1"
                    value={bytes}
                    onChange={(e) => setBytes(e.target.value)}
                  />
                </label>
              </div>
              <button className="btn primary" {...pause} disabled={!validExtra} onClick={when(() => decide("budget_extension"))}>
                Extend budget and queue resume
              </button>
            </>
          ) : (
            <>
              <button className="btn primary" {...pause} onClick={when(() => decide("once"))}>
                Approve once
              </button>
              {offers.includes("operation") && (
                <button className="btn" {...pause} onClick={when(() => decide("operation"))}>
                  Allow this operation for this task
                </button>
              )}
              {offers.includes("risk_labels") && (
                <button className="btn" {...pause} onClick={when(() => decide("risk_labels"))}>
                  Allow {operation?.labels?.join(", ")} for this task
                </button>
              )}
            </>
          )}
          <button className="btn danger" {...pause} onClick={when(() => decide("deny"))}>
            Deny
          </button>
        </fieldset>
      )}
      {state === "outcome_unknown" && (
        <fieldset className="task-decision" disabled={busy}>
          <legend>Outcome uncertain</legend>
          <p>The previous action may have run. Closing this task does not undo external effects.</p>
          <p>{task.recoverable
            ? "A saved checkpoint is available. Recovery requires a new approval before resuming."
            : task.restartable
              ? "Retry starts from the beginning using the original inbox assignment."
              : "No recoverable checkpoint is available."}</p>
          {(task.recoverable || task.restartable) && (
            <>
              <label className="task-ack">
                <input type="checkbox" checked={acknowledge} onChange={(e) => setAcknowledge(e.target.checked)} />{" "}
                <span>I acknowledge retrying may duplicate external effects.</span>
              </label>
              <button
                className="btn"
                {...pause}
                disabled={!acknowledge}
                onClick={when(retry)}
              >
                {task.recoverable ? "Recover for fresh approval" : "Retry"}
              </button>
            </>
          )}
          <button className="btn danger" {...pause} onClick={when(() => cancel("close"))}>
            Close without replay
          </button>
        </fieldset>
      )}
      {offers.includes("cancel") && (
        <>
          {["running", "resuming"].includes(state) && (
            <p>Cancellation stops further authorisation; it cannot undo an action already started.</p>
          )}
          <button className="btn" {...pause} disabled={busy} onClick={when(() => cancel("cancel"))}>
            Cancel task
          </button>
        </>
      )}
      </div>
      <footer className="task-card-foot">
        {compact && (
          <Link className="btn sm" to={`/approvals/${encodeURIComponent(task.id)}`}>
            View task details →
          </Link>
        )}
        <Disclosure title="Task reference">
          <dl className="task-reference">
            <div>
              <dt>Task ID</dt>
              <dd>{task.id}</dd>
            </div>
            {task.parentId && (
              <div>
                <dt>Parent task</dt>
                <dd>{task.parentId}</dd>
              </div>
            )}
            {task.sessionId && (
              <div>
                <dt>Conversation</dt>
                <dd>{task.sessionId}</dd>
              </div>
            )}
            {task.expiresAt && (
              <div>
                <dt>Authority expires</dt>
                <dd>{task.expiresAt}</dd>
              </div>
            )}
          </dl>
        </Disclosure>
      </footer>
    </section>
  );
}

function Budget({ label, spent, limit, prefix = "" }: { label: string; spent: number | string; limit: number | string; prefix?: string }) {
  const bounded = Number(limit) > 0;
  return <div className="budget-metric"><span className="meta">{label}</span><div><b>{prefix}{spent}</b><span className="meta"> / {bounded ? `${prefix}${limit}` : "uncapped"}</span></div>{bounded && <progress aria-label={label} value={Math.min(Number(spent), Number(limit))} max={Number(limit)} />}</div>;
}
