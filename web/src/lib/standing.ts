import type { Bot, InboxItem, TaskApproval } from "../api";
import { date, type Snapshot } from "../hearth/model";
import { inboxSummary } from "../hearth/presentation";
import { scheduleZone } from "../hearth/schedule";
import { homeRequests } from "./homeRequests";
import { underway } from "./today";

/** True when current, false when failed, "part" when more was there, unset until answered. */
export interface Reads { workspace?: boolean; hobs?: boolean; approvals?: boolean; activity?: boolean | "part" }

export const ACTIVITY_LIMIT = 200;
// No task outlives a day.
const TASK_LIFE = 24 * 60 * 60_000;

/** The latest that hob work missing from a full list could have ended, 0 when none is. */
export function unreadUntil(items: readonly InboxItem[]) {
  if (items.length < ACTIVITY_LIMIT) return 0;
  return Math.min(Date.now(), ...items.map(item => Date.parse(item.created_at ?? "")).filter(Number.isFinite)) + TASK_LIFE;
}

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

// A round of checks with sites that never answer can take over a minute.
const STALLED = 3 * 60_000;

/** What the reader should know about the rest of the page. */
function notes(state: Snapshot, read: Reads) {
  const missing = keys.filter(key => read[key] === false).map(key => SOURCES[key]);
  const checked = Date.parse(state.last);
  return [
    missing.length && `Some records did not load: ${missing.join(", ")}.`,
    read.activity === "part" && "Only the latest hob activity was checked.",
    checked > 0 && Date.parse(state.now) - checked > STALLED && `Schedules and watches may have stopped. They were last checked ${date(state.last, scheduleZone(state.prefs.timezone))}.`,
  ].filter(note => typeof note === "string");
}

/** What may be claimed, and what to say about the rest. */
export const known = (state: Snapshot, read: Reads) => ({
  needsKnown: !!(read.workspace && read.hobs && read.approvals),
  runningKnown: !!(read.workspace && read.hobs && read.activity === true),
  hobsKnown: read.hobs !== false,
  checking: keys.some(key => read[key] === undefined),
  notes: notes(state, read),
});

/** What needs the reader, what is running, and what can't be said. */
export function standing({ state, team, bots, lead = "", approvals, activity, sessions, read }: StandingFacts) {
  const inbox = inboxSummary(state, team, bots, approvals, sessions as Record<string, { ask?: unknown }>);
  return {
    requests: homeRequests(inbox, approvals, Object.fromEntries(bots.map(bot => [bot.id, sessions[bot.id]?.ask?.reason])), state.demo),
    questions: inbox.prompts.length,
    running: underway(state, team, lead, bots.map(bot => bot.id), activity, approvals),
    ...known(state, read),
  };
}
