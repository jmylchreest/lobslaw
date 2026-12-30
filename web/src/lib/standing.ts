import type { Bot, InboxItem, TaskApproval } from "../api";
import type { Snapshot } from "../hearth/model";
import { inboxSummary } from "../hearth/presentation";
import { homeRequests } from "./homeRequests";
import { underway } from "./today";

/** True when current, false when failed or cut short, unset until answered. */
export interface Reads { workspace?: boolean; hobs?: boolean; approvals?: boolean; activity?: boolean }

const SOURCES: Record<keyof Reads, string> = { workspace: "jobs and deliveries", hobs: "your hobs", approvals: "task approvals", activity: "recent hob activity" };
const keys = Object.keys(SOURCES) as (keyof Reads)[];

export interface StandingFacts {
  state: Snapshot;
  team?: string;
  bots: Bot[];
  lead?: string;
  approvals: TaskApproval[];
  activity: readonly InboxItem[];
  sessions: Record<string, { ask?: { reason?: string } | null } | undefined>;
  read: Reads;
}

/** What needs the reader, what is running, and what can't be said. */
export function standing({ state, team, bots, lead = "", approvals, activity, sessions, read }: StandingFacts) {
  const inbox = inboxSummary(state, team, bots, approvals, sessions as Record<string, { ask?: unknown }>);
  return {
    requests: homeRequests(inbox, approvals, Object.fromEntries(bots.map(bot => [bot.id, sessions[bot.id]?.ask?.reason])), state.demo),
    questions: inbox.prompts.length,
    running: underway(state, team, lead, bots.map(bot => bot.id), activity, approvals),
    needsKnown: !!(read.workspace && read.hobs && read.approvals),
    runningKnown: !!(read.workspace && read.hobs && read.activity),
    checking: keys.some(key => read[key] === undefined),
    unread: keys.filter(key => read[key] === false).map(key => SOURCES[key]),
  };
}
