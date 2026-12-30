import type { TaskApproval } from "../api";
import type { ChatMessage } from "../components/ChatSessions";
import { chatWorkEntries, chatRequests, hearthJobEntries, safeTitle, type JobThread, type ThreadEntry } from "../hearth/jobThreads";
import { jobStepTitle, type LiveJobStatus } from "../hearth/liveJobs";
import { date, type Artifact, type Delivery, type Job, type Progress } from "../hearth/model";
import { deliveryKind, deliveryTag, fileKilobytes, listTime, plainText } from "../hearth/presentation";
import { progressForWork } from "../hearth/progress";

export interface JobSources {
  deliveries: readonly Delivery[];
  artifacts?: readonly Artifact[] | null;
  progress?: readonly Progress[] | null;
  approvals: readonly TaskApproval[];
  demo?: boolean;
}

export function threadEntries(thread: JobThread, { deliveries, progress, approvals, demo }: JobSources, messages: readonly ChatMessage[]): ThreadEntry[] {
  return thread.job
    ? hearthJobEntries({ job: thread.job, deliveries, progress, approvals, messages, demo })
    : chatWorkEntries({ live: thread.live!, deliveries, progress, request: chatRequests(messages).get(thread.id) });
}

/** The line under the title: where the job stands. */
export function jobIntro(thread: JobThread, name: string, progress?: readonly Progress[] | null) {
  if (thread.live) {
    const steps = thread.live.steps, done = steps.filter(step => step.status === "done").length;
    const count = `${done} of ${steps.length} ${steps.length === 1 ? "step" : "steps"} done.`;
    const state = { "needs you": " Waiting for you.", failed: " One could not finish.", stopped: " Stopped.", queued: " Queued." }[thread.state] ?? "";
    return count + state;
  }
  const job = thread.job!;
  switch (job.state) {
    case "queued": case "admitted": return `Queued. ${name} hasn’t started yet.`;
    case "working": {
      const latest = progressForWork(progress, { job: job.id, tasks: job.task ? [job.task] : [] });
      if (!latest) return `${name} is working on it.`;
      return latest.percent === undefined ? latest.step : `${latest.step} · ${latest.percent}%`;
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
export function jobSource(job: Pick<Job, "origin"> | undefined, { jobs, artifacts, lead }: { jobs: readonly Job[]; artifacts: readonly Artifact[]; lead?: string }): { words: string; to?: string; asked: boolean } {
  if (!job) return { words: "From the main chat", to: lead && `/bots/${encodeURIComponent(lead)}`, asked: true };
  const [kind, ...rest] = (job.origin ?? "").split(":");
  const id = rest.join(":");
  const report = () => artifacts.find(a => a.id === id);
  const reportPath = () => report() && `/artifacts/${encodeURIComponent(id)}`;
  switch (kind) {
    case "schedule": return { words: "From a schedule", to: "/schedules", asked: false };
    case "monitor": return { words: "From a watch", to: "/schedules", asked: false };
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
export function recordRows(thread: JobThread, entries: readonly ThreadEntry[], { artifacts, demo, hob }: Pick<JobSources, "artifacts" | "demo"> & { hob: (id: string) => string }): RecordRow[] {
  const rows: RecordRow[] = (thread.live?.steps ?? []).map(step => {
    const [mark, end] = stepWords[step.status];
    const ended = Date.parse(step.item.completed_at ?? "");
    return { key: step.item.id, mark, title: safeTitle(jobStepTitle(step)), detail: joined(hob(step.item.recipient), when(ended)), end };
  });
  for (const entry of entries) {
    if (entry.kind === "step" && thread.job) {
      const [mark, words] = events[entry.event];
      rows.push({ key: entry.key, mark, title: `${hob(entry.bot)} ${words}`, detail: entry.at > 1 ? date(new Date(entry.at).toISOString()) : undefined });
    } else if (entry.kind === "progress") {
      const { step, percent, bot } = entry.entry;
      rows.push({ key: entry.key, mark: "running", title: step, detail: joined(hob(bot), when(entry.at)), end: percent === undefined ? undefined : `${percent}%` });
    } else if (entry.kind === "permission" && thread.job) {
      rows.push({ key: entry.key, mark: "waiting", title: "Needs your answer", detail: "In the messages about this job", end: "Waiting" });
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

