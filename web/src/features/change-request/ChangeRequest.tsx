import { type ComponentProps } from "react";
import { SubmitButton } from "../../components/ui";
import "./change-request.css";

/** Brings the form into view, ready to type. */
export function focusChangeRequest() {
  document.getElementById("hb-followup")?.scrollIntoView({ block: "start" });
  document.getElementById("hb-revision")?.focus({ preventScroll: true });
}

export function ChangeRequest({ hob, others, text, onText, target, onTarget, action, onSubmit, busy, disabled }: {
  hob: string; others: readonly { id: string; name: string }[];
  text: string; onText: (value: string) => void; target: string; onTarget: (value: string) => void;
  action: () => void; onSubmit: ComponentProps<"form">["onSubmit"]; busy: boolean; disabled: boolean;
}) {
  const label = target ? "Hand off" : "Ask for changes";
  return <section className="hb-change-request" id="hb-followup" aria-labelledby="hb-followup-title">
    <h2 id="hb-followup-title">Change this version</h2>
    <form action={action} onSubmit={onSubmit}>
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
    </form>
  </section>;
}
