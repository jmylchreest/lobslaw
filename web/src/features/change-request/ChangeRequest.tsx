import { useEffect, useId, useRef, useState, type ComponentProps } from "react";
import { SubmitButton } from "../../components/ui";
import { Button } from "../../ui/button";
import { Field } from "../../ui/field";
import { PillChoice, Pills } from "../../ui/pills";
import { Notice } from "../../ui/notice";
import "./change-request.css";

/** Opens the sheet for deep links and callers outside the report. */
export function focusChangeRequest() {
  document.getElementById("hb-followup-open")?.click();
}

/** React resets forms after actions, which would undo the chosen hob. */
function keepFields(form: HTMLFormElement) {
  const keep = (event: Event) => event.preventDefault();
  form.addEventListener("reset", keep);
  return () => form.removeEventListener("reset", keep);
}

export function ChangeRequest({ hob, others, text, onText, target, onTarget, action, onSubmit, busy, disabled, problem, onClose, onAsk }: {
  hob: string; others: readonly { id: string; name: string }[];
  text: string; onText: (value: string) => void; target: string; onTarget: (value: string) => void;
  action: () => void; onSubmit: ComponentProps<"form">["onSubmit"]; busy: boolean; disabled: boolean;
  /** What is known about a follow-up that got no clear answer. */
  problem?: string;
  onClose: () => void; onAsk?: (question: string) => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const heading = useId();
  const question = useRef<string>(undefined);
  const [ask, setAsk] = useState(false);
  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (!element.open) element.showModal();
    return () => { if (element.open) element.close(); };
  }, []);
  const close = () => dialog.current?.close();
  const label = ask ? "Send question" : target ? "Hand off" : "Ask for changes";
  return <dialog ref={dialog} className="hb-change-request" aria-labelledby={heading} onClose={() => {
    // Strict Mode can reopen the dialog before its cleanup close event arrives.
    if (dialog.current?.open) return;
    onClose();
    if (question.current !== undefined) onAsk?.(question.current);
  }}
    onClick={event => { if (event.target === event.currentTarget) close(); }}>
    <form ref={keepFields} action={ask ? () => { question.current = text; close(); } : action} onSubmit={ask ? undefined : onSubmit}>
      <div className="hb-change-head">
        <h2 id={heading}>{ask ? "Ask about this report" : "Change this report"}</h2>
        <Button icon="close" iconOnly onClick={close}>Close</Button>
      </div>
      <div className="hb-change-content">
        {onAsk && <Pills label="What do you want?" value={ask ? "ask" : "change"} onChange={mode => setAsk(mode === "ask")}
          options={[{ value: "ask", label: "Ask about it" }, { value: "change", label: "Change it" }]} />}
        <Field label={ask ? "Your question" : "What should change?"}>{props => <textarea {...props} autoFocus required maxLength={4000} rows={3}
          value={text} disabled={busy} onChange={e => onText(e.target.value)} />}</Field>
        {!ask && <PillChoice label="Who should take it?" value={target} onChange={onTarget}
          options={[{ value: "", label: hob }, ...others.map(other => ({ value: other.id, label: other.name }))]} />}
        {problem && <Notice>{problem}</Notice>}
      </div>
      <div className="hb-change-footer">
        <Button onClick={close}>Cancel</Button>
        <SubmitButton className="hb-btn primary" busy={busy} disabled={disabled} pendingLabel={label}>{label}</SubmitButton>
      </div>
    </form>
  </dialog>;
}
