import type { TaskApproval, TaskChoice } from "../api";

/** Fired once a decision is accepted, so lists of requests refresh at once. */
export const TASK_DECIDED = "lobslaw:task-decided";

export function taskState(task: TaskApproval): string {
  return task.state?.replace("TASK_APPROVAL_STATE_", "").toLowerCase() || "unknown";
}

export const stateLabels: Record<string, string> = {
  waiting: "Needs approval", ready: "Queued", running: "Running", resuming: "Resuming",
  completed: "Completed", cancelled: "Cancelled", denied: "Denied", expired: "Expired", failed: "Failed", outcome_unknown: "Outcome unknown",
};

export const stateHelp: Record<string, string> = {
  waiting: "Review what is being requested, then choose how this task can proceed.",
  ready: "Approved, waiting for the worker to resume.", running: "The agent is carrying out this task.", resuming: "The agent is continuing from its saved checkpoint.",
  completed: "This task has finished. Review the result and execution evidence below.", cancelled: "This task was closed. No further work will be authorised.",
  denied: "The requested permission was denied.", expired: "The task's authority has expired.", outcome_unknown: "The last operation has an uncertain outcome. Review its evidence before deciding what happens next.",
};

export const stateText = (task: TaskApproval) => {
  const state = taskState(task);
  return state === "ready" && task.restarts?.length && !task.operation ? "Waiting for the worker to retry from the beginning." : stateHelp[state];
};

const REDACTED = /\[REDACTED\]|%5BREDACTED%5D/i;
export const HIDDEN_NOTICE = "The hidden part will run too. Only allow this if you know what it is.";

/** Whether part of what runs has been blanked out. */
export function hasHiddenParts(operation: TaskApproval["operation"]) {
  if (!operation) return false;
  if (operation.hasHiddenParts) return true;
  return REDACTED.test(JSON.stringify([operation.action, operation.resource, operation.parameters]));
}

/** Still waiting on the person. */
export const undecided = (task: TaskApproval) => ["waiting", "outcome_unknown"].includes(taskState(task));

export type TaskCategory = "needs" | "active" | "finished";
export const taskCategory = (task: TaskApproval): TaskCategory =>
  undecided(task) ? "needs" : ["ready", "running", "resuming"].includes(taskState(task)) ? "active" : "finished";

export type Offer = TaskChoice | "recover" | "restart" | "close" | "cancel";

/** Everything that can be done to a task as it stands. */
export function taskOffers(task: TaskApproval): Offer[] {
  const state = taskState(task), operation = task.operation, offers: Offer[] = [];
  if (state === "waiting") {
    if (operation?.requiresBudgetExtension) offers.push("budget_extension");
    else {
      offers.push("once");
      if (operation?.grantable) offers.push("operation");
      // The server only takes these two as a wider grant.
      if (operation?.grantable && operation.labels?.length && operation.labels.every(label => label === "reads" || label === "writes")) offers.push("risk_labels");
    }
    offers.push("deny");
  }
  if (state === "outcome_unknown") {
    if (task.recoverable) offers.push("recover");
    else if (task.restartable) offers.push("restart");
    offers.push("close");
  }
  if (["waiting", "ready", "running", "resuming"].includes(state)) offers.push("cancel");
  return offers;
}

/** The extra allowance typed, or nothing while it can't be sent. */
export function extraBudget(calls: string, spend: string, data: string, dataUnit = 1) {
  const tool_calls = Number(calls), spend_usd = Number(spend), bytes = Number(data) * dataUnit, egress_bytes = Math.round(bytes);
  const numbers = [tool_calls, spend_usd, bytes];
  const sendable = numbers.every(n => Number.isFinite(n) && n >= 0) && Number.isSafeInteger(tool_calls)
    && Number.isSafeInteger(egress_bytes) && Math.abs(bytes - egress_bytes) < 1e-3
    && (tool_calls > 0 || spend_usd > 0 || egress_bytes > 0);
  return sendable ? { tool_calls, spend_usd, egress_bytes } : undefined;
}

/** Running out of time changes the state but not the revision. */
export const version = (task: TaskApproval) => `${task.revision} ${taskState(task)}`;

/** True when the request on screen was changed by something other than this reader. */
export const changedUnder = (seen: TaskApproval, now: TaskApproval, own?: string) =>
  version(now) !== version(seen) && now.revision !== own && (undecided(seen) || undecided(now));
