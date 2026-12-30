import { useSyncExternalStore } from "react";
import type { Bot, BotDeleteImpact } from "../api";

type Roster = (update: (bots: Bot[]) => Bot[]) => void;
const count = (n: number, noun: string) => `${n} ${noun}${n === 1 ? "" : "s"}`;
const said = (error: unknown) => error instanceof Error ? error.message : String(error);

/** A stale read must not arm a later confirmation. */
export function latestOnly() { let current = 0; return { start() { const id = ++current; return { current: () => id === current }; }, cancel() { current++; } }; }

/** Held work is left to finish, so it is named apart. */
export function impactText(name: string, impact: BotDeleteImpact): string[] {
  const lines = [`Delete ${name}? ${count(impact.queued_jobs, "queued job")} and ${count(impact.schedules, "schedule")} will be cancelled.`];
  if (impact.held_jobs > 0) lines.push(`${count(impact.held_jobs, "job")} already under way ${impact.held_jobs === 1 ? "is" : "are"} left to finish.`);
  return lines;
}

// Kept here so leaving the page does not forget a change in flight.
const writing = new Set<string>();
const listeners = new Set<() => void>();
const subscribe = (listener: () => void) => { listeners.add(listener); return () => { listeners.delete(listener); }; };
function mark(id: string, on: boolean) {
  if (on) writing.add(id); else writing.delete(id);
  listeners.forEach(listener => listener());
}
export const useWriting = (id: string) => useSyncExternalStore(subscribe, () => writing.has(id), () => false);

/** Shows the change at once, and puts it back if refused. */
export async function changeHob(bot: Bot, patch: Pick<Partial<Bot>, "enabled" | "tools">, deps: {
  updateBot: (id: string, patch: Partial<Bot>) => Promise<Bot>; setRoster: Roster; setMessage: (message: string) => void;
}, words: { done: string; refused: string }): Promise<void> {
  // One at a time, as each needs the last one's revision.
  if (writing.has(bot.id)) return;
  mark(bot.id, true);
  const swap = (change: Partial<Bot>) => deps.setRoster(bots => bots.map(other => other.id === bot.id ? { ...other, ...change } : other));
  deps.setMessage("");
  swap(patch);
  try {
    swap(await deps.updateBot(bot.id, { revision: bot.revision, ...patch }));
    deps.setMessage(words.done);
  } catch (error) {
    swap(Object.fromEntries(Object.keys(patch).map(key => [key, bot[key as keyof typeof patch]])));
    deps.setMessage(`${words.refused} ${said(error)}`);
  } finally {
    mark(bot.id, false);
  }
}

/** The hob leaves at once, and comes back if refused. */
export async function removeHob(bot: Bot, deps: {
  deleteBot: (id: string) => Promise<unknown>; setRoster: Roster; reload: () => Promise<void>; leave: () => void; setMessage: (message: string) => void;
}): Promise<void> {
  const name = bot.display_name || bot.id;
  deps.setMessage("");
  deps.leave();
  deps.setRoster(bots => bots.filter(other => other.id !== bot.id));
  try {
    await deps.deleteBot(bot.id);
  } catch (error) {
    deps.setRoster(bots => bots.some(other => other.id === bot.id) ? bots : [...bots, bot]);
    deps.setMessage(`${name} was not deleted. ${said(error)}`);
    return;
  }
  deps.setMessage(`${name} deleted`);
  await deps.reload();
}
