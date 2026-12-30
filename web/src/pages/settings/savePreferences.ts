import type { Prefs } from "../../hearth/model";
import { timeZoneOrBrowser } from "../../hearth/timezone";

export type PrefPatch = Partial<Omit<Prefs, "checksPaused">>;

export class Overtaken extends Error {
  constructor() { super("Someone else changed this first. The latest is shown; change it again if you still want yours."); }
}

/** Writes a change over the newest preferences, unless someone else changed the same one. */
export async function savePreferences(patch: PrefPatch, seen: PrefPatch, read: () => Promise<Prefs>, write: (next: Prefs) => Promise<unknown>) {
  const latest = await read();
  for (const key of Object.keys(patch) as (keyof PrefPatch)[]) {
    if (latest[key] !== seen[key] && latest[key] !== patch[key]) throw new Overtaken();
  }
  const next = { ...latest, ...patch };
  await write({ ...next, timezone: timeZoneOrBrowser(next.timezone) });
}
