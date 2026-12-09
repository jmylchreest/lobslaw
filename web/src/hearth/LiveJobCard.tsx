import { useState, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { api, type InboxItem, type TaskApproval } from "../api";
import { Markdown } from "../components/Markdown";
import { useAsyncAction, useLoad } from "../components/ui";
import { Icon } from "./Icon";
import { useApprovalDrawer } from "./ApprovalDrawer";
import { requestCopy } from "./presentation";
import { formatElapsed, jobElapsed, jobProgress, jobStepResult, jobStepTitle, liveJobLabels, liveJobStatus, liveStepLabels, statusFromTask, truncatedJobResult, type LiveJob, type LiveJobReport, type LiveJobStep } from "./liveJobs";

export function LiveJobCard({
  job,
  title,
  reports,
  names,
  portrait,
  demo,
  onChanged,
}: {
  job: LiveJob;
  title: string;
  reports: LiveJobReport[];
  names: Map<string, string>;
  portrait?: (id: string, size: number, state?: "working" | "waiting") => ReactNode;
  demo?: boolean;
  onChanged: () => void;
}) {
  const { pending, run } = useAsyncAction();
  const drawer = useApprovalDrawer();
  const [stopping, setStopping] = useState<string>();
  const [expanded, setExpanded] = useState(false);
  const [error, setError] = useState("");
  const [decisions, setDecisions] = useState<Record<string, TaskApproval | "stopped">>({});
  const steps = job.steps.map((step) => {
    const local = decisions[step.item.id];
    if (local === "stopped" && step.status === "queued" && !step.item.task_id)
      return { ...step, status: "stopped" as const };
    if (local && local !== "stopped" && BigInt(local.revision) > BigInt(step.approval?.revision ?? 0)) {
      return { ...step, approval: local, status: statusFromTask(local) || step.status };
    }
    return step;
  });
  const status = liveJobStatus(steps);
  const label = status === "done" && reports.length ? "Ready to read" : liveJobLabels[status];
  const name = (step: LiveJobStep) => names.get(step.item.recipient) || step.item.recipient;
  function stop(step: LiveJobStep) {
    if (pending) return;
    setStopping(step.item.id);
    setError("");
    run(() => stopStep(step));
  }

  async function stopStep(step: LiveJobStep) {
    try {
      // The task could have been admitted since the card last polled.
      const current = await api.readItem(step.item.recipient, step.item.id);
      let decision: TaskApproval | "stopped";
      if (current.task_id) {
        const { record } = await api.taskApproval(current.task_id);
        if (!["queued", "working", "waiting"].includes(statusFromTask(record)))
          throw new Error("This step is no longer active.");
        decision = (await api.cancelTask(record)).record;
      } else {
        if (current.status !== "pending") throw new Error("This step has already been picked up.");
        await api.actOnItem(current.recipient, current.id, "cancel");
        decision = "stopped";
      }
      setDecisions((prior) => ({ ...prior, [step.item.id]: decision }));
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not stop this step.");
    } finally {
      onChanged();
    }
  }

  const progress = jobProgress(steps);
  const elapsed = jobElapsed(steps, Date.now());
  const waiting = steps.find(step => step.status === "waiting" || step.status === "uncertain");
  const hobs = [...new Set(steps.map(step => step.item.recipient))];
  const reviews = steps.filter(step => step.item.task_id && (step.status === "waiting" || step.status === "uncertain"));
  return (
    <article className="hb-live-job" aria-label="Live job" data-job-id={job.id}>
      <header className="hb-live-job-head">
        <h2>{title}</h2>
        <span className={`hb-live-job-status ${status}`} role="status">{label}</span>
      </header>
      {/* One segment per step; the line below says the same in words. */}
      <div className="hb-live-job-segments" aria-hidden="true">{steps.map(step => <i key={step.item.id} data-status={step.status} />)}</div>
      <p className="hb-live-job-summary">
        {hobs.map(hob => <span key={hob}>{portrait?.(hob, 16)}</span>)}
        <span>{progress.label}{waiting && ` · ${name(waiting)} is waiting on you`}{elapsed !== undefined && ` · ${formatElapsed(elapsed)}`}</span>
      </p>
      {!!reviews.length && <div className="hb-live-job-links">
        {reviews.map((step) => {
          const label = <>{step.status === "waiting" ? "Review request" : "Review uncertain outcome"} · {name(step)} <Icon name="arrow" size={14} /></>;
          return drawer
            ? <button key={step.item.id} type="button" className="hb-text-btn" aria-haspopup="dialog"
                onClick={() => drawer.open({ task: step.item.task_id!, bot: step.item.recipient, heading: requestCopy({ name: name(step), approval: step.approval }).heading })}>{label}</button>
            : <Link key={step.item.id} to={`/approvals/${encodeURIComponent(step.item.task_id!)}`}>{label}</Link>;
        })}
      </div>}
      {/* Steps and reports stay in the page while closed, so a ?work= link can find and open them. */}
      <details className="hb-live-job-details" onToggle={(e) => setExpanded(e.currentTarget.open)}>
        <summary>Job details</summary>
        <p className="hb-live-job-request">{title}</p>
        <ol className="hb-live-job-steps">
          {steps.map((step) => (
            <li key={step.item.id} data-work-id={step.item.id} data-status={step.status}>
              {portrait?.(step.item.recipient, 20, step.status === "working" ? "working" : step.status === "waiting" ? "waiting" : undefined)}
              <Link
                to={`/bots/${encodeURIComponent(step.item.recipient)}?work=${encodeURIComponent(step.item.id)}`}
                aria-label={`Open ${name(step)}’s step: ${jobStepTitle(step)}`}
              >
                <strong>{name(step)}</strong> <span>{jobStepTitle(step)}</span>
              </Link>
              <small>{step.status === "done" && <Icon name="check" size={14} />}{liveStepLabels[step.status]}</small>
            </li>
          ))}
        </ol>
        {!!reports.length && <div className="hb-live-job-links">
          {reports.map((report) => (
            <Link key={report.id} to={report.to}>
              Read report: {report.title} <Icon name="arrow" size={14} />
            </Link>
          ))}
        </div>}
        {expanded &&
          steps.map((step) => {
            const taskID = step.item.task_id;
            const canStop =
              !demo &&
              !step.item.truncated_fields?.includes("task_id") &&
              (taskID ? ["queued", "working", "waiting", "tracked"].includes(step.status) : step.status === "queued");
            return (
              <section key={step.item.id}>
                <h3>
                  {name(step)} · {jobStepTitle(step)}
                </h3>
                {step.status === "done" && <StepResult step={step} />}
                {step.item.error && step.status === "failed" && <p>{step.item.error}</p>}
                {taskID && <Link to={`/approvals/${encodeURIComponent(taskID)}`}>View task record</Link>}
                {canStop && (
                  <button
                    type="button"
                    className="hb-text-btn"
                    disabled={pending}
                    aria-label={`Stop step: ${jobStepTitle(step)}`}
                    onClick={() => stop(step)}
                  >
                    {pending && stopping === step.item.id ? "Stopping…" : "Stop step"}
                  </button>
                )}
              </section>
            );
          })}
      </details>
      {error && <p role="alert">{error}</p>}
    </article>
  );
}

function StepResult({ step }: { step: LiveJobStep }) {
  const item = truncatedJobResult(step);
  return item ? <FullStepResult key={`${item.recipient}:${item.id}:${item.revision}`} step={step} item={item} /> : <ResultText text={jobStepResult(step)} />;
}

function FullStepResult({ step, item }: { step: LiveJobStep; item: InboxItem }) {
  const { data, loading, error, reload } = useLoad(() => api.readItem(item.recipient, item.id));
  const text = jobStepResult(step, data ?? undefined);
  return <>
    <ResultText text={text} />
    {!text && loading && <p role="status">Loading full result…</p>}
    {!text && error && <p role="status">Could not load the full result. <button type="button" className="hb-text-btn" onClick={reload}>Retry</button></p>}
  </>;
}

function ResultText({ text }: { text?: string }) {
  return text ? <div className="hb-live-job-result"><Markdown>{text}</Markdown></div> : null;
}
