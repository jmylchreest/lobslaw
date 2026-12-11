import { useActionState, useEffect, useId, useRef, useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { SubmitButton } from "../components/ui";
import { useDesk } from "./Hearth";
import { HobPicker, jobTaker } from "./HobPicker";
import { Icon } from "./Icon";
import { threadPath } from "./jobThreads";
import { id, type Job } from "./model";
import { emptyDraft, jobTitle, type JobDraft } from "./newJobDraft";

/** New job: says what needs doing and who takes it, then starts it now or carries it to the schedule form. */
export function NewJob({ initial, onDraft, onClose }: { initial: JobDraft; onDraft: (draft: JobDraft) => void; onClose: () => void }) {
  const { state, bots, team, mutate } = useDesk();
  const navigate = useNavigate();
  const dialog = useRef<HTMLDialogElement>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const htmlId = useId();
  const [draft, setDraft] = useState(initial);
  const text = draft.text.trim();
  // A hob remembered from before may have gone off duty since; Auto takes it then.
  const bot = bots.some(b => b.id === draft.bot && b.enabled) ? draft.bot : "";
  const job = { title: jobTitle(text), outcome: text, ...jobTaker(bots, bot, team, state.notes), formats: ["pdf"] };
  const ready = !!text && !!job.bot;
  const running = useRef(false);
  // A retry of the same job reuses its request id, so the server starts it once.
  const sent = useRef<{ body: string; request: string }>(undefined);
  const [error, start, busy] = useActionState(async () => {
    const body = JSON.stringify(job);
    if (sent.current?.body !== body) sent.current = { body, request: id() };
    try {
      const started = await mutate<Job>("jobs", { ...job, request: sent.current.request });
      onDraft(emptyDraft);
      dialog.current?.close();
      navigate(threadPath(started.id));
      return "";
    } catch (error) {
      return (error as Error).message;
    } finally {
      running.current = false;
    }
  }, "");

  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (!element.open) element.showModal();
    field.current?.focus();
    return () => { if (element.open) element.close(); };
  }, []);

  function change(next: Partial<JobDraft>) {
    const changed = { ...draft, ...next };
    setDraft(changed);
    onDraft(changed);
  }

  function begin(event: FormEvent<HTMLFormElement>) {
    if (running.current || !ready) return event.preventDefault();
    running.current = true;
  }

  function later() {
    onDraft(emptyDraft);
    dialog.current?.close();
    navigate("/schedules/new?cadence=once", { state: { job: { text: draft.text, bot } } });
  }

  const close = () => { if (!busy) dialog.current?.close(); };
  return <dialog ref={dialog} className="hb-new-job" aria-labelledby={`${htmlId}-title`} onClose={onClose}
    onCancel={event => { if (busy) event.preventDefault(); }} onClick={event => { if (event.target === event.currentTarget) close(); }}>
    <form className="hb-new-job-in" action={start} onSubmit={begin} aria-busy={busy || undefined}>
      <header className="hb-new-job-head">
        <h2 id={`${htmlId}-title`}>New job</h2>
        <button type="button" className="hb-icon-btn" aria-label="Close" disabled={busy} onClick={close}><Icon name="close" size={18} /></button>
      </header>
      <div className="hb-sb-field">
        <label htmlFor={`${htmlId}-text`}>What needs doing?</label>
        <textarea id={`${htmlId}-text`} ref={field} required maxLength={12000} rows={4} readOnly={busy}
          placeholder="Compare our prices with three competitors." value={draft.text} onChange={event => change({ text: event.target.value })} />
      </div>
      <HobPicker bots={bots} value={bot} onChange={bot => { if (!busy) change({ bot }); }} />
      {error && !busy && <p className="hb-new-job-error" role="alert">{error}</p>}
      <footer className="hb-new-job-foot">
        <button type="button" className="hb-btn" disabled={busy} onClick={later}>Schedule for later</button>
        <SubmitButton className="hb-btn primary" busy={busy} disabled={!ready} pendingLabel="Starting…">Start now</SubmitButton>
      </footer>
    </form>
  </dialog>;
}
