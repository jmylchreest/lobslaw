import { api, type TaskApproval } from "../api";

const PAGE_LIMIT = 20;

/** Every page of task approvals; partial when some could not be read. */
export async function loadApprovals(signal?: AbortSignal) {
  const records: TaskApproval[] = [];
  const seen = new Set<string>();
  let after = "";
  for (let page = 0; page < PAGE_LIMIT; page++) {
    try {
      const result = await api.taskApprovals(after, signal);
      records.push(...(result.records ?? []));
      if (!result.nextAfterId) return { records, partial: false };
      after = result.nextAfterId;
      if (seen.has(after)) break;
      seen.add(after);
    } catch (error) {
      if (page === 0 || signal?.aborted) throw error;
      break;
    }
  }
  return { records, partial: true };
}
