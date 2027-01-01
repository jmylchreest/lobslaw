import { ApprovalPreview, approvalOutcome } from "../../components/ApprovalPreview";
import { useState } from "react";
import { Link } from "react-router-dom";
import { api, type PendingDecision, type TaskApproval } from "../../api";
import { HELD_WHY, useHeldWhileNew } from "../../lib/holdNew";
import { hasHiddenParts, HIDDEN_NOTICE, TASK_DECIDED } from "../../lib/taskDecision";
import { toolDisplayName } from "../../toolNames";
import { CodeBlock } from "../../ui/code-block";
import { Card } from "../../ui/card";
import { ButtonLink } from "../../ui/button-link";
import { Button } from "../../ui/button";
import { Notice } from "../../ui/notice";

/** Every surface answers the same record, once, using its existing owner check. */
export function DecisionButtons({ id, decide, approveTo }: { id: string; decide: (approve: boolean) => Promise<unknown>; approveTo?: string }) {
  const [pending, setPending] = useState(false);
  const [done, setDone] = useState<string>();
  const [error, setError] = useState("");
  const { fresh, guard, box } = useHeldWhileNew(id);
  const answer = async (approve: boolean) => {
    if (pending || done) return;
    setPending(true);
    setError("");
    try { await decide(approve); setDone(approve ? "approved" : "denied"); window.dispatchEvent(new Event(TASK_DECIDED)); }
    catch { setError("The decision could not be recorded. Refresh to check whether it is still waiting."); }
    finally { setPending(false); }
  };
  return <div ref={box}>
    {done ? <p role="status">{approvalOutcome(done)}</p> : <>
      {approveTo ? <ButtonLink to={approveTo}>Approve</ButtonLink> : <Button disabled={pending} busy={fresh} onClick={guard(() => void answer(true))}>Approve</Button>}
      <Button disabled={pending} busy={fresh} onClick={guard(() => void answer(false))}>Deny</Button>
      {fresh && <span className="sr-only">{HELD_WHY}</span>}
    </>}
    {error && <p role="alert">{error}</p>}
  </div>;
}

export function TaskDecisionButtons({ task }: { task: TaskApproval }) {
  if (task.state !== "TASK_APPROVAL_STATE_WAITING") return null;
  return <div>
    <CodeBlock>{[task.operation?.action === "tool:exposed_turn" ? toolDisplayName(task.operation.resource || "") : task.operation?.action, task.operation?.action === "tool:exposed_turn" ? undefined : task.operation?.resource, task.operation?.parameters && JSON.stringify(task.operation.parameters, null, 2)].filter(Boolean).join("\n")}</CodeBlock>
    {hasHiddenParts(task.operation) && <p>{HIDDEN_NOTICE}</p>}
    {task.operation?.requiresBudgetExtension && <p>Approving needs an extra budget. Open the request to choose the amount.</p>}
    <DecisionButtons key={`${task.id}:${task.revision}`} id={`${task.id}:${task.revision}`} approveTo={task.operation?.requiresBudgetExtension ? `/approvals/${encodeURIComponent(task.id)}` : undefined} decide={approve => api.decideTask(task, approve ? "once" : "deny")} />
  </div>;
}

export function PendingDecisions({ prompts, names }: { prompts: PendingDecision[]; names: Map<string, string> }) {
  return <>{prompts.map(prompt => <Card key={prompt.id} title={prompt.channel === "bot" ? `${names.get(prompt.session_id) || "Your hob"} needs your approval` : "Your approval is needed"}
    foot={prompt.channel === "bot" && <Link to={`/bots/${encodeURIComponent(prompt.session_id)}`}>Open conversation</Link>}>
    {prompt.preview ? <ApprovalPreview preview={prompt.preview} name={names.get(prompt.session_id)} /> : <p>{prompt.reason}</p>}
    {!prompt.preview && prompt.resource && <CodeBlock>{prompt.action === "tool:exposed_turn" ? toolDisplayName(prompt.resource) : [prompt.action, prompt.resource].filter(Boolean).join(": ")}</CodeBlock>}
    {prompt.delivery_failed && <Notice title="Telegram could not receive this approval.">Check that the Telegram bot can send you messages and press Start if needed. You can answer here.</Notice>}
    <DecisionButtons id={prompt.id} decide={approve => api.resolvePrompt(prompt.id, approve)} />
  </Card>)}</>;
}
