import type { Bot, InboxItem, TaskApproval } from "../api";
import type { Delivery, Job, Snapshot } from "./model";

type SessionActivity = { ask?: unknown; busy?: boolean };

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
