import type { InboxItem, TaskApproval } from "../api";
import { sourceSubject } from "../sourceBlocks";
import { legacyAskReceipt } from "./agentExchanges";

export type LiveJobStatus = "queued" | "working" | "waiting" | "tracked" | "done" | "failed" | "stopped" | "uncertain";
export interface LiveJobStep { item: InboxItem; reply?: InboxItem; approval?: TaskApproval; status: LiveJobStatus }
export interface LiveJob { id: string; steps: LiveJobStep[]; at: number }
export interface LiveJobReport { id: string; turn: string; title: string; to: string }

const taskStatuses: Record<string, LiveJobStatus> = {
  READY: "queued", RUNNING: "working", RESUMING: "working", WAITING: "waiting", COMPLETED: "done",
  CANCELLED: "stopped", DENIED: "stopped", EXPIRED: "stopped", OUTCOME_UNKNOWN: "uncertain",
};
const inboxStatuses: Record<string, LiveJobStatus> = {
  pending: "queued", claimed: "working", waiting: "tracked", done: "done", failed: "failed", cancelled: "stopped",
};
export const liveJobLabels: Record<LiveJobStatus, string> = {
  queued: "Queued", working: "Working", waiting: "Needs approval", tracked: "In progress",
  done: "Completed", failed: "Failed", stopped: "Stopped", uncertain: "Outcome uncertain",
};
export const statusFromTask = (task: TaskApproval) => taskStatuses[task.state.replace("TASK_APPROVAL_STATE_", "")];
const timestamp = (s?: string) => Date.parse(s ?? "") || 0;
export const jobStepTitle = (step: LiveJobStep) => sourceSubject(step.item.subject) || (step.item.kind === "question" ? "Answer a question" : "Assigned work");
const usefulResult = (text?: string) => !!text?.trim() && text !== legacyAskReceipt && text !== "completed without a reply";
export function jobStepResult(step: LiveJobStep, full?: InboxItem) {
  const item = full?.id === step.item.id ? full : step.item;
  const reply = full?.id === step.reply?.id ? full : step.reply;
  const complete = (row: InboxItem | undefined, field: "result" | "body") => row?.truncated_fields?.includes(field) ? undefined : row?.[field];
  return [complete(item, "result"), complete(reply, "result"), complete(reply, "body"), step.approval?.result].find(usefulResult);
}

export function truncatedJobResult(step: LiveJobStep) {
  if (step.item.truncated_fields?.includes("result")) return step.item;
  if (step.reply?.truncated_fields?.some(field => field === "result" || field === "body")) return step.reply;
}

export function liveJobStatus(steps: LiveJobStep[]): LiveJobStatus {
  if (steps.every(step => step.status === "done")) return "done";
  for (const status of ["waiting", "uncertain", "working", "tracked", "queued", "failed", "stopped"] as const) {
    if (steps.some(step => step.status === status)) return status;
  }
  return "tracked";
}

/** A step's own label: short beside its portrait, and a paused step is the reader's to unblock. The card keeps "Completed" and "Needs approval". */
export const liveStepLabels: Record<LiveJobStatus, string> = { ...liveJobLabels, waiting: "Needs you", done: "Done" };
const ended = new Set<LiveJobStatus>(["done", "failed", "stopped"]);
const second = 1000;
const minute = 60 * second;
const hour = 60 * minute;

export function jobProgress(steps: readonly LiveJobStep[]) {
  const done = steps.filter(step => step.status === "done").length;
  const needs = steps.filter(step => step.status === "waiting" || step.status === "uncertain").length;
  const next = steps.findIndex(step => step.status !== "done");
  const over = steps.every(step => ended.has(step.status));
  return { total: steps.length, done, needs, over, label: over || next < 0 ? `${done} of ${steps.length} steps` : `Step ${next + 1} of ${steps.length}` };
}

/** How long the job has run: to its last completion once every step has ended, to now before that. */
export function jobElapsed(steps: readonly LiveJobStep[], now: number) {
  const starts = steps.map(step => timestamp(step.item.created_at)).filter(Boolean);
  if (!starts.length) return undefined;
  const start = Math.min(...starts);
  const end = steps.every(step => ended.has(step.status)) ? Math.max(...steps.map(step => timestamp(step.item.completed_at))) : now;
  return end >= start ? end - start : undefined;
}

export function formatElapsed(ms: number) {
  if (ms < minute) return `${Math.floor(ms / second)}s`;
  if (ms < hour) return `${Math.floor(ms / minute)}m ${Math.floor((ms % minute) / second)}s`;
  return `${Math.floor(ms / hour)}h ${Math.floor((ms % hour) / minute)}m`;
}

/** With `known`, a step survives its hob being deleted. */
export function liveJobsForRoom(bot: string, workshopBots: readonly string[], inbox: readonly InboxItem[], activity: readonly InboxItem[], approvals: readonly TaskApproval[], known?: ReadonlySet<string>) {
  const scope = new Set(workshopBots);
  const key = (item: InboxItem) => `${item.recipient}:${item.id}`;
  const rows = new Map(activity.map(item => [key(item), item]));
  for (const item of inbox) {
    const existing = rows.get(key(item));
    if (!existing || BigInt(item.revision ?? 0) >= BigInt(existing.revision ?? 0)) rows.set(key(item), item);
  }
  const receipts = new Map<string, InboxItem>();
  for (const item of rows.values()) {
    if (item.recipient === bot && item.correlation_id && (item.kind === "answer" || item.kind === "result")) {
      receipts.set(`${item.sender}:${item.correlation_id}`, item);
    }
  }
  const taskByID = new Map(approvals.map(task => [task.id, task]));
  const jobs = new Map<string, LiveJob>();
  const covered = new Set<string>();
  for (const item of rows.values()) {
    if (!item.origin_turn_id || !scope.has(item.recipient) && (!known || known.has(item.recipient)) || (item.kind !== "task" && item.kind !== "question")) continue;
    if (item.sender !== `bot:${bot}` && !(item.recipient === bot && item.sender === "operator")) continue;
    const candidate = item.task_id ? taskByID.get(item.task_id) : undefined;
    const approval = candidate?.actor === `bot:${item.recipient}` ? candidate : undefined;
    const reply = receipts.get(`bot:${item.recipient}:${item.id}`);
    // The terminal inbox update is written after the task finishes, so it
    // may arrive before the parent view's next approval poll.
    const status = item.status === "done" ? "done" : (approval && statusFromTask(approval)) || inboxStatuses[item.status] || "tracked";
    const step = { item, reply, approval, status };
    const at = timestamp(item.created_at);
    const prior = jobs.get(item.origin_turn_id);
    if (prior) { prior.steps.push(step); prior.at = Math.min(prior.at, at); }
    else jobs.set(item.origin_turn_id, { id: item.origin_turn_id, steps: [step], at });
    covered.add(key(item));
    if (reply) covered.add(key(reply));
  }
  for (const job of jobs.values()) job.steps.sort((a, b) => timestamp(a.item.created_at) - timestamp(b.item.created_at) || a.item.id.localeCompare(b.item.id));
  return { jobs: [...jobs.values()], covers: (item: InboxItem) => covered.has(key(item)) };
}
