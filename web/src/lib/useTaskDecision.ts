import { useEffect, useState } from "react";
import { api, type TaskApproval, type TaskChoice } from "../api";
import { useFeedback } from "../components/Motion";
import { send, useDecision } from "./decisions";
import { extraBudget, taskOffers, taskState, type Offer } from "./taskDecision";

/** The one way to decide on a task. Each decision carries the task and revision passed in. */
export function useTaskDecision(task: TaskApproval, { reload, onStart, dataUnit = 1 }: {
  reload: () => unknown;
  onStart?: () => void;
  /** Bytes in one unit of the extra data typed. */
  dataUnit?: number;
}) {
  const decision = useDecision(task.id);
  const busy = decision?.phase === "sending";
  const [acknowledge, setAcknowledge] = useState(false);
  const [calls, setCalls] = useState("0");
  const [spend, setSpend] = useState("0");
  const [data, setData] = useState("0");
  const notify = useFeedback();
  useEffect(() => {
    setAcknowledge(false);
    setCalls("0");
    setSpend("0");
    setData("0");
  }, [task.id, task.revision, task.state, task.recoverable, task.restartable]);

  function act(offer: Offer, action: () => Promise<{ record: TaskApproval }>) {
    const sent = send(task, offer, action);
    if (!sent) return;
    onStart?.();
    void sent.then(async done => {
      if (done.phase !== "accepted") return;
      await reload();
      notify("Task decision saved");
    });
  }

  const extra = extraBudget(calls, spend, data, dataUnit);
  return {
    state: taskState(task), offers: taskOffers(task), busy, decision,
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
