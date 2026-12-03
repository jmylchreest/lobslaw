import { useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { hearthApi, type Job } from "./model";

export const instructionBytes = (text: string) => new TextEncoder().encode(text.trim()).length;
const maxSkillDraftBytes = 8_000;

export function reusableJobSteps(job: Pick<Job, "outcome">) {
  const request = job.outcome.replaceAll("[sample approval]", "").trim();
  return `1. Gather the current inputs needed for this job. Ask for missing inputs before proceeding.\n2. Do the work described below with the current inputs.\n3. Check the findings and return the result with sources and a next step.\n\nOriginal brief:\n${request}`;
}

export function TeachOnce({ job, skillAvailable }: { job: Job; skillAvailable: boolean }) {
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState(() => job.title.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^[-]+|[-]+$/g, "").slice(0, 63) || "repeat-this-job");
  const [steps, setSteps] = useState(() => reusableJobSteps(job));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const bytes = instructionBytes(steps);
  const tooLong = bytes > maxSkillDraftBytes;

  return <section className="hb-card stack" aria-label="Teach it once">
    <h2>Teach it once</h2>
    <p>Reuse the steps from this finished job.</p>
    <div className="hb-actions"><Link className="hb-btn" to={`/schedules/new?from=${encodeURIComponent(job.id)}`}>Save as a routine</Link>
      <button className="hb-btn" type="button" disabled={!skillAvailable} aria-expanded={open} onClick={() => setOpen(value => !value)}>Save as a skill</button></div>
    {!skillAvailable && <small>Enable self-learning on this node to save skill drafts.</small>}
    {open && <form className="stack" onSubmit={async event => {
      event.preventDefault();
      if (busy || tooLong) return;
      setBusy(true); setError("");
      try {
        const saved = await hearthApi.post<{ reviewPath: string }>(`teach-skill/${encodeURIComponent(job.id)}`, { name, steps });
        if (saved.reviewPath !== "/learned") throw new Error("Draft saved. Open Learned proposals to review it.");
        navigate(saved.reviewPath);
      } catch (err) { setError((err as Error).message); }
      finally { setBusy(false); }
    }}>
      <label>Skill name<input value={name} onChange={event => setName(event.target.value)} required pattern="[a-z0-9][a-z0-9-]{0,62}" maxLength={63}/></label>
      <label>Reusable steps<textarea value={steps} onChange={event => setSteps(event.target.value)} required aria-invalid={tooLong} rows={8}/></label>
      <small>{bytes.toLocaleString()} / {maxSkillDraftBytes.toLocaleString()} UTF-8 bytes</small>
      {tooLong && <p role="alert">Shorten these instructions to 8,000 bytes before saving.</p>}
      {error && <p role="alert">{error}</p>}
      <button className="hb-btn primary" type="submit" disabled={busy || tooLong}>{busy ? "Saving…" : "Save skill draft"}</button>
    </form>}
  </section>;
}
