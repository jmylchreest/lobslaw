import { useCallback, useEffect, useRef, useState } from "react";
import { api, type PendingDecision } from "../../api";
import { TASK_DECIDED } from "../../lib/taskDecision";

const POLL_MS = 7000;

/** Read from the node on every mount, including a full phone reload. */
export function usePendingDecisions() {
  const [state, setState] = useState<{ prompts: PendingDecision[]; loaded: boolean; failed: boolean; deliveryFailed: boolean }>({ prompts: [], loaded: false, failed: false, deliveryFailed: false });
  const active = useRef(false);
  const reading = useRef(false);
  const check = useCallback(async () => {
    if (reading.current) return;
    reading.current = true;
    try {
      const { prompts, delivery_failed } = await api.pendingDecisions();
      if (active.current) setState({ prompts, loaded: true, failed: false, deliveryFailed: delivery_failed });
    } catch {
      if (active.current) setState(before => ({ ...before, loaded: true, failed: true }));
    } finally { reading.current = false; }
  }, []);
  useEffect(() => {
    active.current = true;
    void check();
    const poll = () => { if (!document.hidden) void check(); };
    const timer = setInterval(poll, POLL_MS);
    window.addEventListener(TASK_DECIDED, poll);
    document.addEventListener("visibilitychange", poll);
    return () => { active.current = false; clearInterval(timer); window.removeEventListener(TASK_DECIDED, poll); document.removeEventListener("visibilitychange", poll); };
  }, [check]);
  return { ...state, check };
}
