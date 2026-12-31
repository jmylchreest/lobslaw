import { useEffect, useRef, useState } from "react";
import { api, type TaskApproval, type TaskChoice } from "../api";
import { useFeedback } from "../components/Motion";
import { useAsyncAction } from "../components/ui";
import { extraBudget, taskOffers, taskState, type Offer } from "./taskDecision";

/** A pending action that leaves the reader free to move to another page. */
function useUnheldAction() {
  const [pending, setPending] = useState(false);
  const running = useRef(false);
  function run(action: () => Promise<void>) {
    if (running.current) return;
    running.current = true;
    setPending(true);
    void action().finally(() => {
      running.current = false;
      setPending(false);
    });
  }
  return { pending, run };
}

/** The one way to decide on a task. Each decision carries the task and revision passed in. */
export function useTaskDecision(task: TaskApproval, { reload, onStart, onAccepted, onRefused, unheld, dataUnit = 1 }: {
  reload: () => unknown;
  onStart?: () => void;
  /** Told only once the server has accepted, with its record. */
  onAccepted?: (record: TaskApproval, offer: Offer) => void;
  /** The task may have changed under the reader, so read it again. */
  onRefused?: () => unknown;
  /** A transition would hold back navigation until the server answers. */
  unheld?: boolean;
  /** Bytes in one unit of the extra data typed. */
  dataUnit?: number;
}) {
  const transition = useAsyncAction();
  const [error, setError] = useState<Error | null>(null);
  const [acknowledge, setAcknowledge] = useState(false);
  const [calls, setCalls] = useState("0");
  const [spend, setSpend] = useState("0");
  const [data, setData] = useState("0");
  const notify = useFeedback();
  const free = useUnheldAction();
  const { pending: busy, run } = unheld ? free : transition;
  useEffect(() => {
    setAcknowledge(false);
    setCalls("0");
    setSpend("0");
    setData("0");
    setError(null);
  }, [task.id, task.revision, task.state, task.recoverable, task.restartable]);

  function act(offer: Offer, action: () => Promise<{ record: TaskApproval }>) {
    if (busy) return;
    setError(null);
    onStart?.();
    run(async () => {
      try {
        const answer = await action();
        if (answer?.record) onAccepted?.(answer.record, offer);
        await reload();
        notify("Task decision saved");
      } catch (err) {
        setError(err as Error);
        await onRefused?.();
      }
    });
  }

  const extra = extraBudget(calls, spend, data, dataUnit);
  return {
    state: taskState(task), offers: taskOffers(task), busy, error,
    acknowledge, setAcknowledge, calls, setCalls, spend, setSpend, data, setData, validExtra: !!extra,
    decide(choice: TaskChoice) {
      if (choice === "budget_extension" && !extra) return;
      act(choice, () => api.decideTask(task, choice, choice === "budget_extension" ? extra : undefined));
    },
    /** Recovers from the saved checkpoint where there is one, else starts again. */
    retry: () => task.recoverable
      ? act("recover", () => api.recoverTask(task, acknowledge))
      : act("restart", () => api.restartTask(task, acknowledge)),
    cancel: (offer: "cancel" | "close") => act(offer, () => api.cancelTask(task)),
  };
}
