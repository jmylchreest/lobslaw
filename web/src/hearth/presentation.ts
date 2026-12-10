import type { Bot, InboxItem, TaskApproval } from "../api";
import { sourceSubject } from "../sourceBlocks";
import { date, type Delivery, type Job, type Snapshot } from "./model";

type SessionActivity = { ask?: unknown; busy?: boolean };
const MINUTE = 60_000;
const HOUR_MINUTES = 60;

/** How long ago something happened: minutes within the hour, the clock time today, the date before that. */
export function age(value: string) {
  const mins = Math.max(0, Math.floor((Date.now() - Date.parse(value)) / MINUTE));
  if (mins < 1) return "Just now";
  if (mins < HOUR_MINUTES) return `${mins}m ago`;
  return new Date(value).toDateString() === new Date().toDateString()
    ? new Date(value).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })
    : date(value);
}

export const botName = (bots: Bot[], id: string) => bots.find(bot => bot.id === id)?.display_name || id || "Hob";

export type InboxSummary = ReturnType<typeof inboxSummary>;

export function groupDeliveries(deliveries: readonly Delivery[]) {
  const groups = new Map<string, Delivery[]>();
  const newestFirst = [...deliveries].sort((a, b) => Date.parse(b.date) - Date.parse(a.date));
  for (const delivery of newestFirst) {
    // Only saved reports repeat; reminders and monitor alerts share titles but are separate events.
    const key = JSON.stringify(delivery.artifact ? [delivery.team, delivery.bot, delivery.title] : [delivery.id]);
    const versions = groups.get(key);
    if (versions) versions.push(delivery);
    else groups.set(key, [delivery]);
  }
  return [...groups.values()].map(versions => ({
    latest: versions[0],
    versions,
    label: versions[0].title + (versions.length > 1 ? ` · ${versions.length} versions` : ""),
  }));
}

export const isActiveJob = (job: Pick<Job, "state">) => ["queued", "admitted", "working"].includes(job.state);

/** A job waiting for approval, or whose outcome is uncertain, needs the person to look at it. */
export const needsReview = (job: Pick<Job, "state">) => job.state === "waiting" || job.state === "uncertain";

export function inboxSummary(state: Snapshot | undefined, team: string | undefined, bots: Bot[], approvals: TaskApproval[], sessions: Record<string, SessionActivity>) {
  const entries = (state?.deliveries || []).filter(d => !team || d.team === team);
  const waiting = (state?.jobs || []).filter(j => needsReview(j) && (!team || j.team === team));
  const requests = approvals.filter(a => a.state === "TASK_APPROVAL_STATE_WAITING" && bots.some(b => a.actor === `bot:${b.id}`));
  const otherApprovals = requests.filter(a => !waiting.some(j => j.task === a.id));
  const prompts = bots.filter(b => sessions[b.id]?.ask);
  return { entries, waiting, requests, otherApprovals, prompts,
    // Repeated deliveries show as one card, so they count once.
    unread: groupDeliveries(entries.filter(d => !d.archived)).filter(group => group.versions.some(d => !d.read)).length,
    needsYou: waiting.length + otherApprovals.length + prompts.length };
}

/** The sample workshop's permission request: the only kind that may be answered in one click. */
export const isSampleRequest = (job: Pick<Job, "state" | "task"> | undefined, demo: boolean | undefined) =>
  !!demo && job?.state === "waiting" && job.task === "sample";

// A pending request's name and plain summary, worded the same on every surface that shows it.
export function requestCopy({ name, job, approval, demo }: {
  name: string;
  job?: Pick<Job, "title" | "state" | "task">;
  approval?: Pick<TaskApproval, "state" | "operation">;
  demo?: boolean;
}) {
  if (job?.state === "uncertain" || approval?.state === "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN") {
    return { heading: `${name}’s last step may have run`, detail: `Check what happened${job ? ` to ${job.title}` : ""} before running it again.` };
  }
  if (isSampleRequest(job, demo)) {
    return { heading: `${name} wants to open Sample notebook`, detail: `Read-only, for ${job!.title} only. The job is paused.` };
  }
  const operation = sourceSubject(approval?.operation?.summary || "")
    || [approval?.operation?.action, approval?.operation?.resource].filter(Boolean).join(" ");
  const paused = job ? `${job.title} is paused until you decide.` : "The task is paused until you decide.";
  return { heading: `${name} needs your approval`, detail: operation ? `${operation.replace(/[.\s]+$/, "")}. ${paused}` : paused };
}

export function hobRole(bot: Pick<Bot, "description" | "is_coordinator">) {
  return bot.description || (bot.is_coordinator ? "Chief of staff" : "Specialist");
}

export function hobStatus(bot: Bot, state: Snapshot | undefined, approvals: TaskApproval[], sessions: Record<string, SessionActivity>, work: InboxItem[]) {
  if (!bot.enabled) return "Off duty";
  if (sessions[bot.id]?.ask || state?.jobs?.some(j => j.bot === bot.id && needsReview(j)) || approvals.some(a => a.actor === `bot:${bot.id}` && a.state === "TASK_APPROVAL_STATE_WAITING")) return "Needs you";
  if (sessions[bot.id]?.busy || state?.jobs?.some(j => j.bot === bot.id && isActiveJob(j)) || work.some(i => i.recipient === bot.id && i.status === "claimed")) return "Working";
  return "Available";
}

/** The update for a delivery and its other versions; a single delivery keeps the original request shape. */
export function deliveryUpdate(versions: readonly Delivery[], value: { read?: boolean; archived?: boolean }) {
  const [first, ...rest] = versions;
  return first && { id: first.id, body: rest.length ? { ...value, versions: rest.map(d => d.id) } : value };
}
