import type { InboxItem, TaskApproval } from "../api";

export const legacyAskReceipt = "delivered inline as the answer to ask_bot";
export const isAgentReply = (item: InboxItem) => item.kind === "answer" || item.kind === "result";
export const isAgentNote = (item: InboxItem) => item.kind === "fyi";
export const isPeerItem = (item: InboxItem) => item.sender.startsWith("bot:") && item.sender !== `bot:${item.recipient}`;

// Once a worker is admitted, its inbox item says "waiting" until the
// durable task settles. Only the task itself can request approval.
export function handoffProgress(item: InboxItem, value: InboxItem, task?: TaskApproval) {
  const taskId = item.task_id || value.task_id;
  const record = task?.id === taskId && task?.actor === `bot:${item.recipient}` ? task : undefined;
  if (value.status === "done") return { label: "No reply recorded", received: true };
  if (value.status === "cancelled") return { label: "Cancelled", received: false };
  switch (record?.state) {
    case "TASK_APPROVAL_STATE_WAITING":
      if (value.status === "waiting") return { label: "Needs approval", action: "Review request", received: false };
      break;
    case "TASK_APPROVAL_STATE_READY": return { label: "Queued", received: false };
    case "TASK_APPROVAL_STATE_RUNNING":
    case "TASK_APPROVAL_STATE_RESUMING": return { label: "Working", received: false };
    case "TASK_APPROVAL_STATE_COMPLETED": return { label: "Completed", received: true, result: record.result };
    case "TASK_APPROVAL_STATE_DENIED": return { label: "Denied", received: false };
    case "TASK_APPROVAL_STATE_CANCELLED": return { label: "Cancelled", received: false };
    case "TASK_APPROVAL_STATE_EXPIRED": return { label: "Expired", received: false };
    case "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN": return { label: "Outcome uncertain", action: "Review task", received: false };
  }
  if (value.status === "failed") return { label: "Couldn’t get a reply", received: false };
  if (value.status === "waiting") return { label: "In progress", action: "View task", received: false };
  return { label: "Waiting for reply", received: false };
}

export function agentExchanges(bot: string, inbox: InboxItem[], activity: InboxItem[]) {
  const rows = new Map(activity.map(item => [item.id, item]));
  for (const item of inbox) rows.set(item.id, item);
  const items = [...rows.values()].filter(isPeerItem);
  const answers = new Map(items.filter(item => isAgentReply(item) && item.correlation_id).map(item => [item.correlation_id!, item]));

  const hidden = new Set<string>();
  // Older ask_bot turns recorded a second question and an inline receipt
  // after the real task completed. Only hide that pair when there is a
  // matching durable exchange, so standalone journals remain readable.
  for (const item of items) {
    const receipt = answers.get(item.id);
    if (item.task_id || item.kind !== "question" || receipt?.result !== legacyAskReceipt || !item.result) continue;
    const at = Date.parse(item.completed_at ?? item.created_at ?? "");
    if (items.some(candidate => candidate.task_id && candidate.kind === "question" && candidate.status === "done" && candidate.sender === item.sender && candidate.recipient === item.recipient && candidate.result === item.result && Math.abs(Date.parse(candidate.completed_at ?? candidate.created_at ?? "") - at) <= 2000)) {
      hidden.add(item.id);
      hidden.add(receipt.id);
    }
  }

  const exchanges = items.filter(item => !hidden.has(item.id) && !isAgentReply(item) && (item.recipient === bot || item.sender === `bot:${bot}`)).map(item => {
    const answer = answers.get(item.id);
    const reply = answer && answer.sender === `bot:${item.recipient}` && item.sender === `bot:${answer.recipient}` ? answer : undefined;
    if (reply) hidden.add(reply.id);
    return { item, reply };
  });
  for (const item of items) {
    if (isAgentReply(item) && !hidden.has(item.id) && (item.recipient === bot || item.sender === `bot:${bot}`)) exchanges.push({ item, reply: undefined });
  }
  return exchanges;
}
