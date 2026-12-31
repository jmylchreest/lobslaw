import type { Progress, Snapshot } from "./model";

/** A report older than this no longer says what the hob is doing now, so its percent and bar go. */
export const PROGRESS_STALE_MS = 5 * 60_000;
export const SECOND = 1000;
export const MINUTE = 60 * SECOND;
export const HOUR = 60 * MINUTE;

/** A hob's latest report as the console shows it; step is the hob's own words and is only ever rendered as plain text. */
export interface ProgressView { bot: string; step: string; percent?: number; age: number; stale: boolean }

/** The server's clock from the snapshot, so ages ignore the browser's clock skew. */
export const serverNow = (state: Pick<Snapshot, "now"> | undefined) => Date.parse(state?.now ?? "") || Date.now();

export function progressView(entry: Progress, now: number): ProgressView {
  const age = Math.max(0, now - (Date.parse(entry.updated) || now));
  const stale = age > PROGRESS_STALE_MS;
  return { bot: entry.bot, step: entry.step, percent: stale ? undefined : entry.percent, age, stale };
}

/** The newest report for a piece of work: its Hearth job, the private turn that started it, or one of its tasks. Entries arrive newest first. */
export function progressForWork(entries: readonly Progress[] | null | undefined, work: { job?: string; turn?: string; tasks?: readonly string[] }) {
  return entries?.find(entry =>
    !!work.job && entry.job === work.job
    || !!work.turn && entry.turn === work.turn
    || !!entry.task && !!work.tasks?.includes(entry.task));
}

/** A hob's newest report on anything. */
export const progressForHob = (entries: readonly Progress[] | null | undefined, bot: string) => entries?.find(entry => entry.bot === bot);

function since(age: number) {
  if (age < MINUTE) return `${Math.floor(age / SECOND)}s`;
  if (age < HOUR) return `${Math.floor(age / MINUTE)}m`;
  return `${Math.floor(age / HOUR)}h`;
}

/** "updated 12s ago", or for a stale report "no update for 6m". */
export const progressAge = (view: ProgressView) => view.stale ? `no update for ${since(view.age)}` : `updated ${since(view.age)} ago`;

/** How much of each of a job's equal step segments a job-level percent fills, from 0 to 1; no percent fills none. */
export function segmentFills(count: number, percent: number | undefined) {
  const filled = percent === undefined ? 0 : percent / 100 * count;
  return Array.from({ length: count }, (_, index) => Math.min(1, Math.max(0, filled - index)));
}
