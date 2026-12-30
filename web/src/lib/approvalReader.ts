import { api, type TaskApproval } from "../api";
import { inTime } from "./inTime";

/** The most the server sends at once. */
export const PAGE = 100;
const WHOLE_EVERY = 10 * 60_000;

const over = new Set<TaskApproval["state"]>(["TASK_APPROVAL_STATE_COMPLETED", "TASK_APPROVAL_STATE_DENIED", "TASK_APPROVAL_STATE_CANCELLED", "TASK_APPROVAL_STATE_EXPIRED"]);

// A lost task can be picked up again until it expires.
const mayChange = (task: TaskApproval, now: number) => !over.has(task.state)
  && !(task.state === "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN" && Date.parse(task.expiresAt ?? "") <= now);

/** Reads every task approval once, then only from the oldest that can still change. */
export function approvalReader() {
  // Oldest first, as the server lists them.
  let known: TaskApproval[] = [];
  let wholeAt = 0;

  return async function read(everything = false) {
    const now = Date.now();
    const whole = everything || known.length < PAGE || now - wholeAt > WHOLE_EVERY;
    const open = known.findIndex(task => mayChange(task, now));
    const kept = whole ? [] : open < 0 ? known : known.slice(0, open);
    const records: TaskApproval[] = [], asked = new Set<string>();
    let after = kept.at(-1)?.id ?? "", partial = false;
    do {
      asked.add(after);
      try {
        const page = await api.taskApprovals(after, inTime(), PAGE);
        records.push(...(page.records ?? []));
        after = page.nextAfterId ?? "";
        partial = asked.has(after) && !!after;
      } catch (error) {
        if (!records.length) throw error;
        partial = true;
      }
    } while (after && !partial);
    const fresh = new Set(records.map(task => task.id));
    // A cut-short read keeps what was already known.
    known = [...kept, ...records, ...(partial ? known.slice(kept.length).filter(task => !fresh.has(task.id)) : [])];
    if (whole && !partial) wholeAt = now;
    return { records: known, partial };
  };
}
