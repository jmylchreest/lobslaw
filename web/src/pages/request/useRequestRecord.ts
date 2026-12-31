import { useCallback, useEffect, useRef, useState } from "react";
import { api, ApiError, type TaskApproval } from "../../api";
import { inTime } from "../../lib/inTime";

const REFRESH_MS = 5000;

/** An older revision never replaces a newer one. */
export const newer = (held: TaskApproval | undefined, next: TaskApproval) =>
  held && Number(next.revision) < Number(held.revision) ? held : next;

/** One request, re-read while its page is open. */
export function useRequestRecord(taskId: string | undefined) {
  const [record, setRecord] = useState<TaskApproval>();
  const [problem, setProblem] = useState<"gone" | "failed">();
  const reading = useRef<{ stop: AbortController; done: Promise<void> }>(undefined);
  const open = useRef(true);
  const accept = useCallback((next: TaskApproval) => {
    if (next.id === taskId) setRecord(held => newer(held, next));
  }, [taskId]);
  /** Reads it afresh, in place of any read still going. */
  const reload = useCallback((): Promise<void> => {
    // An answer can land after the page has gone.
    if (!taskId || !open.current) return Promise.resolve();
    const stop = new AbortController();
    const read = async () => {
      try {
        const { record } = await api.taskApproval(taskId, AbortSignal.any([stop.signal, inTime()]));
        if (stop.signal.aborted) return reading.current?.done;
        if (record.id !== taskId) return setProblem("failed");
        accept(record);
        setProblem(undefined);
      } catch (error) {
        // Whoever asked waits for the read that took its place.
        if (stop.signal.aborted) return reading.current?.done;
        const gone = error instanceof ApiError && error.status === 404;
        if (gone) setRecord(undefined);
        setProblem(gone ? "gone" : "failed");
      }
    };
    const last = reading.current;
    const done = read().finally(() => { if (reading.current?.stop === stop) reading.current = undefined; });
    reading.current = { stop, done };
    last?.stop.abort();
    return done;
  }, [taskId, accept]);
  useEffect(() => {
    open.current = true;
    void reload();
    const timer = setInterval(() => { if (!reading.current) void reload(); }, REFRESH_MS);
    return () => {
      open.current = false;
      clearInterval(timer);
      const last = reading.current;
      reading.current = undefined;
      last?.stop.abort();
    };
  }, [reload]);
  return { record, problem, reload, accept };
}
