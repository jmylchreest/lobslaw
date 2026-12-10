import type { TaskApproval } from "../api";
import { threadOrder, type JobThread } from "./jobThreads";
import type { InboxSummary } from "./presentation";
import type { Job } from "./model";

type SessionActivity = { ask?: unknown };

/** The address of the Board view, which the phone's toggle and bottom bar both open. */
export const BOARD_PATH = "/board";

/** One thing waiting on the reader, as the phone's needs-you banner shows it. */
export type PhoneDecision =
  | { kind: "job"; bot: string; job: Job; thread?: JobThread }
  | { kind: "task"; bot: string; approval: TaskApproval }
  | { kind: "prompt"; bot: string };

/** What the phone banner shows: the first decision in the order the Inbox lists them, and how many more wait. */
export function phoneDecisions(inbox: Pick<InboxSummary, "waiting" | "otherApprovals" | "prompts">, threads: readonly JobThread[]) {
  const all: PhoneDecision[] = [
    ...inbox.waiting.map(job => ({ kind: "job" as const, bot: job.bot, job, thread: threads.find(t => t.kind === "job" && t.id === job.id) })),
    ...inbox.otherApprovals.map(approval => ({ kind: "task" as const, bot: approval.actor.replace(/^bot:/, ""), approval })),
    ...inbox.prompts.map(bot => ({ kind: "prompt" as const, bot: bot.id })),
  ];
  return { first: all[0], more: Math.max(0, all.length - 1) };
}

/** Requests waiting on one hob, as the channel list and the phone chips count them. */
export const hobRequests = (inbox: Pick<InboxSummary, "waiting" | "otherApprovals">, sessions: Record<string, SessionActivity>, bot: string) =>
  inbox.waiting.filter(j => j.bot === bot).length + inbox.otherApprovals.filter(a => a.actor === `bot:${bot}`).length + (sessions[bot]?.ask ? 1 : 0);

/** The job chips in the phone's chips row: every open thread, waiting on you first. */
export const jobChips = (threads: readonly JobThread[]) => threads.filter(thread => thread.open).sort(threadOrder);
