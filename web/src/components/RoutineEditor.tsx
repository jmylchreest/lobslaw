import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, type Bot, type Routine } from "../api";
import { Err, useLoad } from "./ui";
import { weekdays } from "../lib/schedule";
import { cadenceText } from "../lib/scheduleReceiptTime";

export function RoutineEditor({ botId, id, onClose, onSaved }: { botId: string; id: string; onClose: () => void; onSaved: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const { data, error } = useLoad(async () => ({ routines: await api.routines(botId), bots: await api.listBots() }), [botId]);
  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (!element.open) element.showModal();
    return () => { if (element.open) element.close(); };
  }, []);
  const routine = data?.routines.find(row => row.id === id);
  return <dialog ref={dialog} className="hb-new-job" aria-label="Edit schedule" onClose={onClose}>
    <div className="hb-new-job-in">
      {error ? <Err error={error} /> : !data ? <p role="status">Loading schedule…</p> : !routine ? <p role="status">This schedule is no longer available.</p> : <EditRoutine key={id} routine={routine} bots={data.bots} botId={botId} onClose={() => dialog.current?.close()} onSaved={onSaved} />}
      {(!routine || error) && <button type="button" className="hb-btn" onClick={() => dialog.current?.close()}>Close</button>}
    </div>
  </dialog>;
}

function EditRoutine({ routine, bots, botId, onClose, onSaved }: { routine: Routine; bots: Bot[]; botId: string; onClose: () => void; onSaved: () => void }) {
  const fields = routine.schedule.replace(/^(CRON_TZ|TZ)=\S+\s+/, "").split(/\s+/);
  const simple = fields.length === 5 && /^\d+$/.test(fields[0]) && /^\d+$/.test(fields[1]) && fields[2] === "*" && fields[3] === "*";
  const [name, setName] = useState(routine.name);
  const [prompt, setPrompt] = useState(routine.prompt ?? "");
  const [bot, setBot] = useState(botId);
  const [time, setTime] = useState(simple ? `${fields[1].padStart(2, "0")}:${fields[0].padStart(2, "0")}` : "09:00");
  const [days, setDays] = useState(simple ? fields[4] : "*");
  const [zone, setZone] = useState(routine.schedule.match(/^(?:CRON_TZ|TZ)=(\S+)/)?.[1] ?? "UTC");
  const [changeTiming, setChangeTiming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error>();
  async function save(event: FormEvent) {
    event.preventDefault();
    if (busy) return;
    setBusy(true);
    setError(undefined);
    const [hour, minute] = time.split(":").map(Number);
    try {
      await api.editRoutine(botId, routine.id, { name, prompt, bot, schedule: changeTiming ? `CRON_TZ=${zone} ${minute} ${hour} * * ${days}` : routine.schedule });
      onSaved();
    } catch (error) {
      setError(error as Error);
    } finally {
      setBusy(false);
    }
  }
  async function remove() {
    if (busy || !window.confirm(`Delete “${routine.name}”? Future runs will stop. Work already under way will continue.`)) return;
    setBusy(true);
    setError(undefined);
    try {
      await api.deleteRoutine(botId, routine.id);
      onSaved();
    } catch (error) {
      setError(error as Error);
    } finally {
      setBusy(false);
    }
  }
  return <form className="stack" aria-label="Edit schedule" onSubmit={save}>
    <h2>Edit schedule</h2>
    <label>Name<input value={name} onChange={event => setName(event.target.value)} required maxLength={200} /></label>
    <label>What should the hob do?<textarea value={prompt} onChange={event => setPrompt(event.target.value)} required maxLength={8000} /></label>
    <label>Hob<select value={bot} onChange={event => setBot(event.target.value)}>{bots.map(row => <option key={row.id} value={row.id}>{row.display_name || row.id}</option>)}</select></label>
    <p>{cadenceText(routine.schedule)}</p>
    {!simple && <label><input type="checkbox" checked={changeTiming} onChange={event => setChangeTiming(event.target.checked)} />Change timing</label>}
    {(simple || changeTiming) && <>
      <label>Repeat<select value={days} onChange={event => { setDays(event.target.value); setChangeTiming(true); }}>
        <option value="*">Every day</option><option value="1-5">Every weekday</option>
        {weekdays.map(day => <option key={day.day} value={day.day}>Every {day.name}</option>)}
        {!['*', '1-5', ...weekdays.map(day => String(day.day))].includes(days) && <option value={days}>Selected days</option>}
      </select></label>
      <label>Time<input type="time" value={time} onChange={event => { setTime(event.target.value); setChangeTiming(true); }} required /></label>
      <label>Time zone<input value={zone} onChange={event => { setZone(event.target.value); setChangeTiming(true); }} required /></label>
    </>}
    {error && <Err error={error} />}
    <div className="hb-new-job-foot"><button className="hb-btn primary" disabled={busy}>Save schedule</button><button type="button" className="hb-btn" disabled={busy} onClick={remove}>Delete schedule</button><button type="button" className="hb-btn" disabled={busy} onClick={onClose}>Close</button></div>
  </form>;
}
