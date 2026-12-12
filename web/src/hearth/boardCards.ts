import { threadLabel, type JobThread } from "./jobThreads";
import type { Progress } from "./model";
import { progressForWork, progressView, SECOND, MINUTE, HOUR } from "./progress";
import { DAY_MS } from "./presentation";

/** The Board's three columns, in reading order. */
export type BoardColumn = "needs" | "progress" | "done";
/** How far back the Board looks, by when a job ended or, while open, started. */
export type BoardTime = "today" | "week" | "all";

export const BOARD_COLUMNS: readonly { id: BoardColumn; title: string; empty: string }[] = [
  { id: "needs", title: "Needs you", empty: "Nothing is waiting on you." },
  { id: "progress", title: "In progress", empty: "No jobs running. Start one with New job." },
  { id: "done", title: "Finished", empty: "Finished jobs land here." },
];
export const BOARD_TIMES: readonly { id: BoardTime; label: string }[] = [
  { id: "today", label: "Today" },
  { id: "week", label: "This week" },
  { id: "all", label: "All" },
];
/** The time filter's starting choice. */
export const DEFAULT_BOARD_TIME: BoardTime = "week";
const WEEK_MS = 7 * DAY_MS;

/** What one Board card shows; step is the hob's own words and only ever plain text. */
export interface BoardCard {
  thread: JobThread;
  column: BoardColumn;
  /** The server's job number with its prefix; work started in chat has none. */
  label?: string;
  hob: string;
  percent?: number;
  /** "1/2" for work handed out in steps, until a hob reports a percent. */
  fraction?: string;
  step?: string;
  /** When the card last moved: the hob's latest report, else the job's start. */
  moved: number;
}

const startOfDay = (now: number) => new Date(now).setHours(0, 0, 0, 0);

/** The column a thread sits in. */
export function boardColumn(thread: Pick<JobThread, "tone" | "open">): BoardColumn {
  if (thread.tone === "attention") return "needs";
  return thread.open ? "progress" : "done";
}

/** Whether a thread ended, or started while it is open, inside the chosen window. */
export function inBoardTime(thread: Pick<JobThread, "at" | "ended">, time: BoardTime, now: number) {
  if (time === "all") return true;
  return (thread.ended ?? thread.at) >= (time === "today" ? startOfDay(now) : now - WEEK_MS);
}

/** The hob doing the work now: a Hearth job's own hob, or the step in hand for work handed out from chat. */
export function boardHob(thread: Pick<JobThread, "bot" | "live">) {
  const steps = thread.live?.steps ?? [];
  const current = steps.find(step => step.status !== "done") ?? steps.at(-1);
  return current?.item.recipient || thread.bot;
}

/** Whether a hob leads or holds any step of a thread; "" means every hob. */
export function boardHasHob(thread: Pick<JobThread, "bot" | "live">, hob: string) {
  return !hob || thread.bot === hob || !!thread.live?.steps.some(step => step.item.recipient === hob);
}

/** One thread as a card, with the latest progress its hob reported. */
export function boardCard(thread: JobThread, column: BoardColumn, progress: readonly Progress[] | null | undefined, now: number): BoardCard {
  const steps = thread.live?.steps ?? [];
  const tasks = steps.flatMap(step => step.item.task_id ? [step.item.task_id] : []);
  const entry = thread.open ? progressForWork(progress, thread.job ? { job: thread.id, tasks: thread.job.task ? [thread.job.task] : [] } : { turn: thread.id, tasks }) : undefined;
  const view = entry && progressView(entry, now);
  const next = steps.findIndex(step => step.status !== "done");
  return {
    thread, column, label: threadLabel(thread), hob: boardHob(thread),
    percent: view?.percent,
    fraction: steps.length > 1 && next >= 0 ? `${next + 1}/${steps.length}` : undefined,
    step: view && !view.stale ? view.step : undefined,
    moved: entry ? Date.parse(entry.updated) || thread.at : thread.at,
  };
}

/** The Board: each column's cards for the chosen time and hob, waiting and working newest first, done by when it finished. */
export function boardColumns(threads: readonly JobThread[], { time, hob, progress, now }: {
  time: BoardTime; hob: string; progress?: readonly Progress[] | null; now: number;
}): Record<BoardColumn, BoardCard[]> {
  const columns: Record<BoardColumn, BoardCard[]> = { needs: [], progress: [], done: [] };
  for (const thread of threads) {
    const column = boardColumn(thread);
    if (inBoardTime(thread, time, now) && boardHasHob(thread, hob)) columns[column].push(boardCard(thread, column, progress, now));
  }
  columns.needs.sort((a, b) => b.thread.at - a.thread.at);
  columns.progress.sort((a, b) => b.thread.at - a.thread.at);
  columns.done.sort((a, b) => (b.thread.ended ?? b.thread.at) - (a.thread.ended ?? a.thread.at));
  return columns;
}

/** A short age for a card's meta line: "now", "12s ago", "3m ago", "2h ago", "4d ago". */
export function boardAge(at: number, now: number) {
  const age = Math.max(0, now - at);
  if (age < 5 * SECOND) return "now";
  if (age < MINUTE) return `${Math.floor(age / SECOND)}s ago`;
  if (age < HOUR) return `${Math.floor(age / MINUTE)}m ago`;
  if (age < DAY_MS) return `${Math.floor(age / HOUR)}h ago`;
  return `${Math.floor(age / DAY_MS)}d ago`;
}

/** ⌘J or Ctrl+J, which opens and closes the Board's chat dock. */
export const isDockShortcut = (event: Pick<KeyboardEvent, "key" | "metaKey" | "ctrlKey" | "altKey" | "shiftKey">) =>
  (event.metaKey || event.ctrlKey) && !event.altKey && !event.shiftKey && event.key.toLowerCase() === "j";
