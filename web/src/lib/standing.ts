import type { Bot, InboxItem, TaskApproval } from "../api";
import type { Snapshot } from "../hearth/model";
import { inboxSummary } from "../hearth/presentation";
import { homeRequests } from "./homeRequests";
import { underway } from "./today";

/** True when current, false when failed, "part" when more was there, unset until answered. */
export interface Reads { workspace?: boolean; hobs?: boolean; approvals?: boolean; activity?: boolean | "part" }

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

const STALLED = 45_000;

/** What the reads so far can vouch for. */
export const known = (read: Reads) => ({
  needs: !!(read.workspace && read.hobs && read.approvals),
  running: !!(read.workspace && read.hobs && read.activity === true),
  checking: keys.some(key => read[key] === undefined),
});

/** What the reader should know about the rest of the page. */
export function notes(state: Snapshot, read: Reads) {
  const missing = keys.filter(key => read[key] === false).map(key => SOURCES[key]);
  const checked = Date.parse(state.last);
  return [
    missing.length && `Some records did not load: ${missing.join(", ")}.`,
    read.activity === "part" && "Only the latest hob activity was checked.",
    checked > 0 && Date.parse(state.now) - checked > STALLED && "Schedules and watches have stopped running.",
  ].filter(note => typeof note === "string");
}

/** What needs the reader, what is running, and what can't be said. */
export function standing({ state, team, bots, lead = "", approvals, activity, sessions, read }: StandingFacts) {
  const sure = known(read);
  const inbox = inboxSummary(state, team, bots, approvals, sessions as Record<string, { ask?: unknown }>);
  return {
    requests: homeRequests(inbox, approvals, Object.fromEntries(bots.map(bot => [bot.id, sessions[bot.id]?.ask?.reason])), state.demo),
    questions: inbox.prompts.length,
    running: underway(state, team, lead, bots.map(bot => bot.id), activity, approvals),
    needsKnown: sure.needs,
    runningKnown: sure.running,
    hobsKnown: read.hobs !== false,
    checking: sure.checking,
    notes: notes(state, read),
  };
}
