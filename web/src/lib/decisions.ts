import { useSyncExternalStore } from "react";
import { ApiError, type TaskApproval } from "../api";
import { TASK_DECIDED, type Offer } from "./taskDecision";

/** How long to wait before saying no reply has come. */
export const REPLY_MS = 20_000;

export interface Decision {
  offer: Offer;
  /** The request as it was answered. */
  asked: TaskApproval;
  /** "lost": it isn't known whether the answer was taken. */
  phase: "sending" | "accepted" | "refused" | "lost";
  /** The server's record, once accepted. */
  record?: TaskApproval;
  message?: string;
}

// Held above the pages, so leaving one loses nothing.
let decisions: ReadonlyMap<string, Decision> = new Map();
const listeners = new Set<() => void>();
const subscribe = (listener: () => void) => { listeners.add(listener); return () => { listeners.delete(listener); }; };
const all = () => decisions;

function put(id: string, decision?: Decision) {
  const next = new Map(decisions);
  if (decision) next.set(id, decision);
  else next.delete(id);
  decisions = next;
  for (const listener of listeners) listener();
}

export const useDecisions = () => useSyncExternalStore(subscribe, all, all);
export const useDecision = (id: string) => useDecisions().get(id);

/** Drops what is known about a finished send. */
export function forget(id: string) {
  if (decisions.get(id)?.phase !== "sending") put(id);
}
export function forgetAll() {
  decisions = new Map();
  for (const listener of listeners) listener();
}
if (typeof window !== "undefined") window.addEventListener("lobslaw:unauthorized", forgetAll);

const announce = () => { if (typeof window !== "undefined") window.dispatchEvent(new Event(TASK_DECIDED)); };

/** Sends one answer at a time for a task; resolves once it is known how it went. */
export function send(task: TaskApproval, offer: Offer, call: () => Promise<{ record: TaskApproval }>): Promise<Decision> | undefined {
  if (decisions.get(task.id)?.phase === "sending") return;
  const sending: Decision = { offer, asked: task, phase: "sending" };
  put(task.id, sending);
  let current = sending;
  return new Promise(resolve => {
    // A newer send, or a signed-out store, takes no late news.
    const settle = (next: Decision) => {
      clearTimeout(timer);
      if (decisions.get(task.id) === current) {
        current = next;
        put(task.id, next);
        announce();
      }
      resolve(next);
    };
    const failed = (phase: "refused" | "lost", message?: string) => settle({ offer, asked: task, phase, message });
    const timer = setTimeout(() => failed("lost"), REPLY_MS);
    call().then(answer => settle({ offer, asked: task, phase: "accepted", record: answer?.record }), (error: Error) => {
      const refused = error instanceof ApiError && error.status >= 400 && error.status < 500;
      failed(refused ? "refused" : "lost", error instanceof ApiError && error.status ? error.message : undefined);
    });
  });
}
