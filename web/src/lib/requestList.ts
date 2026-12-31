import type { TaskApproval } from "../api";
import { sourceSubject } from "../sourceBlocks";
import { stateLabels, taskCategory, taskState, type TaskCategory } from "./taskDecision";

export { taskCategory };
export type RequestFilter = "all" | TaskCategory;
export const requestFilters: readonly [RequestFilter, string][] = [["all", "All"], ["needs", "Needs you"], ["active", "In progress"], ["finished", "Finished"]];

// Filters only see the loaded page, so a paged list can't speak for every request.
const empty: Record<RequestFilter, [string, string]> = {
  all: ["No requests yet.", "No requests on this page."],
  needs: ["Nothing is waiting on you.", "Nothing on this page is waiting on you."],
  active: ["Nothing is in progress.", "Nothing on this page is in progress."],
  finished: ["Nothing has finished yet.", "Nothing on this page has finished."],
};
export const emptyTitle = (filter: RequestFilter, paged: boolean) => empty[filter][paged ? 1 : 0];

export function requestRow(task: TaskApproval, names: ReadonlyMap<string, string>) {
  const bot = task.actor.startsWith("bot:") ? task.actor.slice(4) : undefined;
  const request = task.transcript?.find(message => message.role === "user" && message.content)?.content || "";
  const title = sourceSubject(task.operation?.summary || request) || (task.coordinatorConversation ? "Conversation" : "Assigned work");
  const state = taskState(task);
  const name = (bot && names.get(bot)) || task.actor.replace(/^(bot|user):/, "");
  return { bot, title, detail: `${name} · ${stateLabels[state] || state.replaceAll("_", " ")}`, needs: taskCategory(task) === "needs" };
}
