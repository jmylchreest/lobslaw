import { personName } from "./personName";
import type { TaskApproval } from "../api";
import { inboxBotId, sourceBlocks, sourceSubject } from "../sourceBlocks";
import { revealProse } from "./hiddenText";
import { stateLabels, taskCategory, taskState, type TaskCategory } from "./taskDecision";

export { taskCategory };
export type RequestFilter = "all" | TaskCategory;
export const requestFilters: readonly [RequestFilter, string][] = [["all", "All"], ["needs", "Needs you"], ["active", "In progress"], ["finished", "Finished"]];
export const ROWS = 50;

// A list that only holds one page can't speak for every request.
export function emptyTitle(filter: RequestFilter, paged = false, noun = "requests") {
  return {
    all: paged ? `No ${noun} on this page.` : `No ${noun} yet.`,
    needs: paged ? "Nothing on this page is waiting on you." : "Nothing is waiting on you.",
    active: paged ? "Nothing on this page is in progress." : "Nothing is in progress.",
    finished: paged ? "Nothing on this page has finished." : "Nothing has finished yet.",
  }[filter];
}

const firstAsked = (task: TaskApproval) => task.transcript?.find(message => message.role === "user" && message.content)?.content || "";

/** What a request is about, in the words it came with. */
export const requestTitle = (task: TaskApproval) =>
  sourceSubject(task.operation?.summary || firstAsked(task)) || (task.coordinatorConversation ? "Conversation" : "Assigned work");

/** The hob whose inbox assignment started it, if one did. */
export function requestSender(task: TaskApproval) {
  const origin = sourceBlocks(firstAsked(task)).find(block => block.kind === "source" && inboxBotId(block.source));
  return origin?.kind === "source" ? inboxBotId(origin.source) : null;
}

export function requestRow(task: TaskApproval, names: ReadonlyMap<string, string>) {
  const bot = task.actor.startsWith("bot:") ? task.actor.slice(4) : undefined;
  const state = taskState(task);
  const name = (bot && names.get(bot)) || (bot || names.get(task.actor) || personName(task.actor));
  return { bot, title: revealProse(requestTitle(task)).replace(/\s+/g, " "), detail: `${name} · ${stateLabels[state] || state.replaceAll("_", " ")}`, needs: taskCategory(task) === "needs" };
}

/** Records are in ID order. */
export function requestPage(records: TaskApproval[], filter: RequestFilter, after: string) {
  const at = records.findIndex(task => task.id === after);
  // The cursor's own request may have gone, with none after it.
  const from = at >= 0 ? at + 1 : records.findIndex(task => task.id > after);
  const start = !after ? 0 : from < 0 ? records.length : from;
  const wanted = (task: TaskApproval) => filter === "all" || taskCategory(task) === filter;
  const later = records.slice(start).filter(wanted), earlier = records.slice(0, start).filter(wanted);
  const rows = later.slice(0, ROWS);
  const before = earlier.length > ROWS ? records[records.indexOf(earlier[earlier.length - ROWS]) - 1]?.id ?? "" : "";
  return {
    rows,
    next: later.length > ROWS ? rows[rows.length - 1].id : undefined,
    previous: earlier.length ? before : undefined,
  };
}
