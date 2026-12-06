import type { Bot, InboxItem, TaskApproval } from "../api";
import type { Job, Snapshot } from "./model";

type SessionActivity = { ask?: unknown; busy?: boolean };

export type InboxSummary = ReturnType<typeof inboxSummary>;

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
    unread: entries.filter(d => !d.read && !d.archived).length,
    needsYou: waiting.length + otherApprovals.length + prompts.length };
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
