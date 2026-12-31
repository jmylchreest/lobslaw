import { type ComponentProps } from "react";
import { SubmitButton } from "../../components/ui";
import { Notice } from "../../ui/notice";
import "./change-request.css";

/** Brings the form into view, ready to type. */
export function focusChangeRequest() {
  document.getElementById("hb-followup")?.scrollIntoView({ block: "start" });
  document.getElementById("hb-revision")?.focus({ preventScroll: true });
}

/** React resets a form after its action, which would undo the chosen hob. */
function keepFields(form: HTMLFormElement) {
  const keep = (event: Event) => event.preventDefault();
  form.addEventListener("reset", keep);
  return () => form.removeEventListener("reset", keep);
}

export function ChangeRequest({ hob, others, text, onText, target, onTarget, action, onSubmit, busy, disabled, problem }: {
  hob: string; others: readonly { id: string; name: string }[];
  text: string; onText: (value: string) => void; target: string; onTarget: (value: string) => void;
  action: () => void; onSubmit: ComponentProps<"form">["onSubmit"]; busy: boolean; disabled: boolean;
  /** What is known about a follow-up that got no clear answer. */
  problem?: string;
}) {
  const label = target ? "Hand off" : "Ask for changes";
  return <section className="hb-change-request" id="hb-followup" aria-labelledby="hb-followup-title">
    <h2 id="hb-followup-title">Change this version</h2>
    <form ref={keepFields} action={action} onSubmit={onSubmit}>
      <label htmlFor="hb-revision">What would you like changed or reviewed?</label>
      <textarea id="hb-revision" required maxLength={4000} rows={3} value={text} onChange={e => onText(e.target.value)} />
      <div className="hb-change-row">
        <label>
          Who should take it?
          <select value={target} onChange={e => onTarget(e.target.value)}>
            <option value="">{hob}</option>
            {others.map(other => <option value={other.id} key={other.id}>Hand off to {other.name}</option>)}
          </select>
        </label>
        <SubmitButton className="hb-btn" busy={busy} disabled={disabled} pendingLabel={label}>{label}</SubmitButton>
      </div>
      {problem && <Notice>{problem}</Notice>}
    </form>
  </section>;
}
