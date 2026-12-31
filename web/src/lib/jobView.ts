import type { TaskApproval } from "../api";
import type { ChatMessage } from "../components/ChatSessions";
import { chatWorkEntries, chatRequests, hearthJobEntries, safeTitle, type JobThread, type ThreadEntry } from "../hearth/jobThreads";
import { jobStepTitle, type LiveJob, type LiveJobStatus } from "../hearth/liveJobs";
import { date, type Artifact, type Delivery, type Job, type Progress } from "../hearth/model";
import { deliveryKind, deliveryTag, fileKilobytes, isSampleRequest, listTime, plainText } from "../hearth/presentation";
import { progressAge, progressForWork, progressView } from "../hearth/progress";

export interface JobSources {
  deliveries: readonly Delivery[];
  artifacts?: readonly Artifact[] | null;
  progress?: readonly Progress[] | null;
  approvals: readonly TaskApproval[];
  demo?: boolean;
  /** The server's clock, to tell when a step is old. */
  now?: number;
}

export function threadEntries(thread: JobThread, { deliveries, progress, approvals, demo }: JobSources, messages: readonly ChatMessage[]): ThreadEntry[] {
  return thread.job
    ? hearthJobEntries({ job: thread.job, deliveries, progress, approvals, messages, demo })
    : chatWorkEntries({ live: thread.live!, deliveries, progress, request: chatRequests(messages).get(thread.id) });
}

function stepsSoFar({ steps }: LiveJob, state: string) {
  const count = (status: LiveJobStatus) => steps.filter(step => step.status === status).length;
  const failed = count("failed"), stopped = count("stopped");
  return [
    `${count("done")} of ${steps.length} ${steps.length === 1 ? "step" : "steps"} done.`,
    state === "needs you" && "Waiting for you.",
    failed > 0 && `${failed === 1 ? "One" : failed} could not finish.`,
    stopped > 0 && (state === "stopped" ? "Stopped." : `${stopped === 1 ? "One" : stopped} stopped.`),
    state === "queued" && "Queued.",
  ].filter(Boolean).join(" ");
}

/** The line under the title: where the job stands. */
export function jobIntro(thread: JobThread, name: string, progress?: readonly Progress[] | null, { now = Date.now(), stopping }: { now?: number; stopping?: boolean } = {}) {
  if (thread.live) return stepsSoFar(thread.live, thread.state);
  const job = thread.job!;
  if (stopping) return "Asked to stop.";
  switch (job.state) {
    case "queued": case "admitted": return `Queued. ${name} hasn’t started yet.`;
    case "working": {
      const latest = progressForWork(progress, { job: job.id, tasks: job.task ? [job.task] : [] });
      if (!latest) return `${name} is working on it.`;
      const view = progressView(latest, now);
      if (view.stale) return `${view.step} · ${progressAge(view)}`;
      return view.percent === undefined ? view.step : `${view.step} · ${view.percent}%`;
    }
    case "waiting": return "Waiting for you.";
    case "uncertain": return `${name} needs you to check a step.`;
    case "delivered": return thread.ended ? `${name} finished this · ${listTime(thread.ended)}.` : `${name} finished this.`;
    case "failed": return `${name} couldn’t finish this.`;
    case "cancelled": return "Stopped.";
    case "denied": return "Stopped. Permission was denied.";
    default: return thread.state;
  }
}

/** Where a job came from, and what to link to. */
export function jobSource(job: Pick<Job, "origin"> | undefined, { jobs, artifacts, lead }: { jobs: readonly Job[]; artifacts: readonly Artifact[]; lead?: string }): { words: string; to?: string; asked: boolean; by?: string } {
  if (!job) return { words: "From the main chat", to: lead && `/bots/${encodeURIComponent(lead)}`, asked: true };
  const [kind, ...rest] = (job.origin ?? "").split(":");
  const id = rest.join(":");
  const report = () => artifacts.find(a => a.id === id);
  const reportPath = () => report() && `/artifacts/${encodeURIComponent(id)}`;
  switch (kind) {
    case "schedule": return { words: "From a schedule", to: "/schedules", asked: false, by: "Schedule" };
    case "monitor": return { words: "From a watch", to: "/schedules", asked: false, by: "Watch" };
    case "retry": {
      const first = jobs.find(j => j.id === id);
      return { words: first?.number ? `Started again from HOB-${first.number}` : "Started again", to: first && `/jobs/${encodeURIComponent(id)}`, asked: true };
    }
    case "revise": return { words: report() ? `Changes to ${safeTitle(report()!.title)}` : "Changes to a report", to: reportPath(), asked: true };
    case "handoff": return { words: report() ? `Handed over from ${safeTitle(report()!.title)}` : "Handed over from a report", to: reportPath(), asked: true };
    default: return { words: "Assignment", asked: true };
  }
}

export type Mark = "done" | "running" | "waiting" | "failed" | "next" | "file";

export interface RecordRow {
  key: string;
  mark: Mark;
  title: string;
  detail?: string;
  end?: string;
  link?: { to: string; label: string; name: string };
  /** A sample request, answered on its card in the messages. */
  answer?: boolean;
}

const stepWords: Record<LiveJobStatus, [Mark, string]> = {
  queued: ["next", "Queued"], working: ["running", "Running"], tracked: ["running", "Running"], waiting: ["waiting", "Waiting"],
  uncertain: ["waiting", "Check"], done: ["done", "Done"], failed: ["failed", "Failed"], stopped: ["failed", "Stopped"],
};
const events = {
  assigned: ["done", "took this job"], handed: ["done", "started"], finished: ["done", "finished"],
  stopped: ["failed", "stopped"], failed: ["failed", "could not finish"], denied: ["failed", "stopped, permission denied"],
} as const;

const when = (at: number) => at > 1 ? listTime(at) : undefined;
const joined = (...parts: (string | undefined | false)[]) => parts.filter(Boolean).join(" · ") || undefined;

/** What has happened so far, one row each. Steps appear only for work the lead shared out. */
export function recordRows(thread: JobThread, entries: readonly ThreadEntry[], { artifacts, demo, now = Date.now(), hob }: Pick<JobSources, "artifacts" | "demo" | "now"> & { hob: (id: string) => string }): RecordRow[] {
  const review = (task: string, name: string) => ({ to: `/approvals/${encodeURIComponent(task)}`, label: "Review", name: `Review ${name}` });
  const rows: RecordRow[] = (thread.live?.steps ?? []).map(step => {
    const [mark, end] = stepWords[step.status];
    const ended = Date.parse(step.item.completed_at ?? "");
    const title = safeTitle(jobStepTitle(step));
    const asks = mark === "waiting" && step.approval;
    return { key: step.item.id, mark, title, detail: joined(hob(step.item.recipient), when(ended)), end, link: asks ? review(asks.id, title) : undefined };
  });
  for (const entry of entries) {
    if (entry.kind === "step" && thread.job) {
      const [mark, words] = events[entry.event];
      rows.push({ key: entry.key, mark, title: `${hob(entry.bot)} ${words}`, detail: entry.at > 1 && !entry.untimed ? date(new Date(entry.at).toISOString()) : undefined });
    } else if (entry.kind === "progress") {
      const view = progressView(entry.entry, now);
      rows.push({ key: entry.key, mark: "running", title: view.step, detail: joined(hob(view.bot), view.stale ? progressAge(view) : when(entry.at)), end: view.percent === undefined ? undefined : `${view.percent}%` });
    } else if (entry.kind === "permission" && thread.job) {
      const sample = isSampleRequest(entry.job, demo);
      rows.push({ key: entry.key, mark: "waiting", title: "Needs your answer", detail: joined(hob(entry.bot), when(entry.at)),
        ...sample ? { answer: true } : { link: review(thread.job.task!, "request") } });
    } else if (entry.kind === "delivery") {
      const d = entry.delivery;
      const files = artifacts?.find(a => a.id === d.artifact)?.versions.find(v => v.number === d.version)?.files;
      const size = files?.reduce((sum, file) => sum + file.size, 0);
      const title = safeTitle(d.title);
      rows.push({
        key: entry.key, mark: "file", title,
        detail: d.artifact
          ? joined(d.version ? `Version ${d.version}` : undefined, files?.length ? `${deliveryTag(files)} ${fileKilobytes(size!)} KB` : undefined, when(entry.at))
          : joined(`${hob(d.bot)} ${deliveryKind(d).verb}`, when(entry.at)) + (d.text ? `\n${plainText(d.text).replace(/\n{3,}/g, "\n\n")}` : ""),
        link: { to: `/inbox/${encodeURIComponent(d.id)}`, label: "Read", name: `Read ${title}` },
      });
    }
  }
  const job = thread.job;
  if (job?.task) {
    rows.push(demo ? { key: "evidence", mark: "file", title: "Execution record", detail: "Sample permission" }
      : { key: "evidence", mark: "file", title: "Execution record", link: { to: `/approvals/${encodeURIComponent(job.task)}`, label: job.state === "uncertain" ? "Inspect recovery" : "Open", name: job.state === "uncertain" ? "Inspect task recovery" : "Open task evidence" } });
  }
  return rows;
}
