import { useState } from "react";
import { Switch } from "../components/ui";
// Hearth's Button carries the hb-btn tones (incl. danger); components/ui has none.
import { Button } from "./Hearth";
import type { Bot, BotDeleteImpact } from "../api";

const count = (n: number, noun: string) => `${n} ${noun}${n === 1 ? "" : "s"}`;

// The server counts what a delete cancels; held work is left to finish, so it is named separately.
export function impactText(name: string, impact: BotDeleteImpact): string[] {
  const lines = [`Delete ${name}? ${count(impact.queued_jobs, "queued job")} and ${count(impact.schedules, "schedule")} will be cancelled.`];
  if (impact.held_jobs > 0) lines.push(`${count(impact.held_jobs, "job")} already under way ${impact.held_jobs === 1 ? "is" : "are"} left to finish.`);
  return lines;
}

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

export function HobManage({bot, leadsTeam, loadImpact, onWorking, onDelete}: {bot: Bot; leadsTeam?: string; loadImpact: () => Promise<BotDeleteImpact>; onWorking: (enabled: boolean) => Promise<void>; onDelete: () => Promise<void>}) {
  const [busy, setBusy] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [impact, setImpact] = useState<BotDeleteImpact>();
  const [impactError, setImpactError] = useState("");
  const name = bot.display_name || bot.id;
  // The counts come from the server only after the ask, so Delete stays disabled until they land.
  const askImpact = () => {
    setConfirming(true);
    setImpact(undefined);
    setImpactError("");
    loadImpact().then(setImpact, error => setImpactError(error instanceof Error ? error.message : String(error)));
  };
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
           {impact ? impactText(name, impact).map(line => <p key={line}>{line}</p>)
             : impactError ? <p role="alert">{impactError}</p>
             : <p>Checking what this cancels…</p>}
           <Button tone="danger" disabled={busy || !impact} onClick={() => { setBusy(true); void onDelete().finally(() => setBusy(false)); }}>Delete hob</Button>
           <Button onClick={() => setConfirming(false)}>Keep</Button></div>
       : <div><Button onClick={askImpact}>Delete hob…</Button></div>}
    </div>
  );
}