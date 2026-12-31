import { useActionState, useRef, useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { SubmitButton } from "../../components/ui";
import { useFeedback } from "../../components/Motion";
import { useOpenPage } from "../../lib/openPage";
import { hearthApi, type Job } from "../../lib/model";

export const instructionBytes = (text: string) => new TextEncoder().encode(text.trim()).length;
const maxSkillDraftBytes = 8_000;

export function reusableJobSteps(job: Pick<Job, "outcome">) {
  const request = job.outcome.replaceAll("[sample approval]", "").trim();
  return `1. Gather the current inputs needed for this job. Ask for missing inputs before proceeding.\n2. Do the work described below with the current inputs.\n3. Check the findings and return the result with sources and a next step.\n\nOriginal brief:\n${request}`;
}

export function TeachOnce({ job, skillAvailable }: { job: Job; skillAvailable: boolean }) {
  const navigate = useNavigate(), here = useOpenPage(), notify = useFeedback();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState(() =>
    job.title.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^[-]+|[-]+$/g, "").slice(0, 63) || "repeat-this-job",
  );
  const [steps, setSteps] = useState(() => reusableJobSteps(job));
  const submitting = useRef(false);
  const bytes = instructionBytes(steps);
  const tooLong = bytes > maxSkillDraftBytes;
  const [error, save, pending] = useActionState(async () => {
    try {
      const saved = await hearthApi.post<{ reviewPath: string }>(`teach-skill/${encodeURIComponent(job.id)}`, { name, steps });
      if (saved.reviewPath !== "/learned") throw new Error("Draft saved. Open Learned proposals to review it.");
      if (here()) navigate(saved.reviewPath);
      else notify("Draft saved. Open Learned proposals to review it.");
      return "";
    } catch (err) {
      return (err as Error).message;
    } finally {
      submitting.current = false;
    }
  }, "");

  function beginSave(event: FormEvent<HTMLFormElement>) {
    if (submitting.current || tooLong) {
      event.preventDefault();
      return;
    }
    submitting.current = true;
  }

  return (
    <section className="hb-card stack" aria-label="Teach it once">
      <h2>Teach it once</h2>
      <p>Reuse the steps from this finished job.</p>
      <div className="hb-actions">
        <Link className="hb-btn" to={`/schedules/new?from=${encodeURIComponent(job.id)}`}>Save as a routine</Link>
        <button className="hb-btn" type="button" disabled={!skillAvailable} aria-expanded={open} onClick={() => setOpen(value => !value)}>Save as a skill</button>
      </div>
      {!skillAvailable && <small>Enable self-learning on this node to save skill drafts.</small>}
      {open && (
        <form className="stack" action={save} onSubmit={beginSave}>
          <label>
            Skill name
            <input value={name} onChange={event => setName(event.target.value)} required pattern="[a-z0-9][a-z0-9-]{0,62}" maxLength={63} />
          </label>
          <label>
            Reusable steps
            <textarea value={steps} onChange={event => setSteps(event.target.value)} required aria-invalid={tooLong} rows={8} />
          </label>
          <small>{bytes.toLocaleString()} / {maxSkillDraftBytes.toLocaleString()} UTF-8 bytes</small>
          {tooLong && <p role="alert">Shorten these instructions to 8,000 bytes before saving.</p>}
          {!pending && error && <p role="alert">{error}</p>}
          <SubmitButton className="hb-btn primary" busy={pending} disabled={tooLong} pendingLabel="Saving…">Save skill draft</SubmitButton>
        </form>
      )}
    </section>
  );
}
