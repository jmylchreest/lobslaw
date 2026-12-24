import { useState } from "react";
import { Switch } from "../components/ui";
// Hearth's Button carries the hb-btn tones (incl. danger); components/ui has none.
import { Button } from "./Hearth";
import type { Bot } from "../api";
import type { Job } from "./model";

// Deleting cancels these; delivered, failed, cancelled and denied jobs are finished.
const UNFINISHED = new Set(["queued", "admitted", "working", "waiting"]);

export function openJobCount(jobs: Job[], bot: string): number {
  return jobs.filter(j => j.bot === bot && UNFINISHED.has(j.state)).length;
}

const count = (n: number, noun: string) => `${n} ${noun}${n === 1 ? "" : "s"}`;

export async function setWorking(bot: Bot, enabled: boolean, deps: {updateBot: (id: string, patch: Partial<Bot>) => Promise<unknown>; reload: () => Promise<void>; setMessage: (m: string) => void}): Promise<void> {
  const name = bot.display_name || bot.id;
  try {
    await deps.updateBot(bot.id, {revision: bot.revision, enabled});
    await deps.reload();
    deps.setMessage(enabled ? `${name} is back at work` : `${name} is switched off`);
  } catch (error) {
    deps.setMessage(error instanceof Error ? error.message : String(error));
  }
}

export async function removeHob(bot: Bot, deps: {deleteBot: (id: string) => Promise<unknown>; reload: () => Promise<void>; navigate: (to: string) => void; setMessage: (m: string) => void}): Promise<void> {
  const name = bot.display_name || bot.id;
  try {
    await deps.deleteBot(bot.id);
    await deps.reload();
    deps.navigate("/hobs");
    deps.setMessage(`${name} deleted`);
  } catch (error) {
    deps.setMessage(error instanceof Error ? error.message : String(error));
  }
}

export function HobManage({bot, leadsTeam, openJobs, schedules, onWorking, onDelete}: {bot: Bot; leadsTeam?: string; openJobs: number; schedules: number; onWorking: (enabled: boolean) => Promise<void>; onDelete: () => Promise<void>}) {
  const [busy, setBusy] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const name = bot.display_name || bot.id;
  return (
    <div className="hb-card stack">
      <h2>Manage</h2>
      <section className="hb-pref-line">
        <div><strong id="hob-working">Working</strong>
          <p>Switched off, {name} takes no new work; queued work waits until it is back.</p></div>
        <Switch aria-labelledby="hob-working" checked={bot.enabled} disabled={busy}
          onChange={enabled => { setBusy(true); void onWorking(enabled).finally(() => setBusy(false)); }} />
      </section>
      {leadsTeam ? <p>{name} leads {leadsTeam}; give that team another lead before deleting {name}.</p>
       : confirming ? <div role="group" aria-label={`Delete ${name}`}>
           <p>Delete {name}? {count(openJobs, "unfinished job")} and {count(schedules, "schedule")} will be cancelled.</p>
           <Button tone="danger" disabled={busy} onClick={() => { setBusy(true); void onDelete().finally(() => setBusy(false)); }}>Delete hob</Button>
           <Button onClick={() => setConfirming(false)}>Keep</Button></div>
       : <div><Button onClick={() => setConfirming(true)}>Delete hob…</Button></div>}
    </div>
  );
}