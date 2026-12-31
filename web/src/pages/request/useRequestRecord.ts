import { useCallback, useEffect, useRef, useState } from "react";
import { api, ApiError, type TaskApproval } from "../../api";

const REFRESH_MS = 5000;

/** An older revision never replaces a newer one. */
export const newer = (held: TaskApproval | undefined, next: TaskApproval) =>
  held && Number(next.revision) < Number(held.revision) ? held : next;

/** One request, re-read while its page is open. */
export function useRequestRecord(taskId: string | undefined) {
  const [record, setRecord] = useState<TaskApproval>();
  const [problem, setProblem] = useState<"gone" | "failed">();
  const asked = useRef(0);
  const shown = useRef(0);
  const accept = useCallback((next: TaskApproval) => {
    if (next.id === taskId) setRecord(held => newer(held, next));
  }, [taskId]);
  const reload = useCallback(async () => {
    if (!taskId) return;
    const turn = ++asked.current;
    try {
      const { record } = await api.taskApproval(taskId);
      // A slower, older read is dropped.
      if (turn < shown.current) return;
      shown.current = turn;
      if (record.id !== taskId) return setProblem("failed");
      accept(record);
      setProblem(undefined);
    } catch (error) {
      if (turn < shown.current) return;
      shown.current = turn;
      const gone = error instanceof ApiError && error.status === 404;
      if (gone) setRecord(undefined);
      setProblem(gone ? "gone" : "failed");
    }
  }, [taskId, accept]);
  useEffect(() => {
    void reload();
    const timer = setInterval(() => void reload(), REFRESH_MS);
    return () => clearInterval(timer);
  }, [reload]);
  return { record, problem, reload, accept };
}
