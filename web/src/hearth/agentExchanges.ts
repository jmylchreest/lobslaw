import type { InboxItem } from "../api";

export const legacyAskReceipt = "delivered inline as the answer to ask_bot";
export const isAgentReply = (item: InboxItem) => item.kind === "answer" || item.kind === "result";
export const isAgentNote = (item: InboxItem) => item.kind === "fyi";
export const isPeerItem = (item: InboxItem) => item.sender.startsWith("bot:") && item.sender !== `bot:${item.recipient}`;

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
