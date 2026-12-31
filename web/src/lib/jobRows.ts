import type { Bot, TaskApproval } from "../api";
import { boardAge, boardColumn, boardColumns, boardHasHob, inBoardTime, type BoardCard, type BoardTime } from "./boardCards";
import { threadPath, type JobThread } from "./jobThreads";
import type { Job, RoutineHistory, Snapshot } from "./model";
import { botName, requestCopy } from "./presentation";
import { cadenceShort } from "./schedule";
import type { HomeRequest } from "./homeRequests";
import { comingUp } from "./today";
import { endedWhen, runWhen } from "./when";

/** One job as the Jobs page lists it. */
export interface JobRow {
  key: string;
  bot: string;
  /** The hob's name, for screen readers; the portrait shows it. */
  hob: string;
  title: string;
  to: string;
  detail: string[];
  end: string;
  tone?: "attention" | "running" | "failed";
}

const capital = (word: string) => word.replace(/^./, c => c.toUpperCase());
const words = (...parts: (string | false | undefined)[]) => parts.filter(part => !!part) as string[];
const named = (title: string) => title.trim() || "Untitled job";

/** What a finished job handed over, named as Files names it. */
function handedOver(job: Job, state: Pick<Snapshot, "deliveries" | "artifacts">) {
  const delivery = state.deliveries?.find(d => d.id === job.delivery);
  if (!delivery) return;
  if (!delivery.artifact) return delivery.kind === "reminder" ? "Reminder" : delivery.kind === "update" ? "Update" : "Note";
  const version = state.artifacts?.find(a => a.id === delivery.artifact)?.versions.find(v => v.number === delivery.version);
  if (version && !version.files?.length) return "Note";
  const formats = new Set(version?.files.map(file => file.format.toUpperCase()));
  return new Intl.ListFormat("en-GB").format(["Report", ...formats]);
}

/** Uncertain steps come first. */
function waitingStep(thread: JobThread) {
  const steps = thread.live?.steps ?? [];
  return steps.find(step => step.status === "uncertain") ?? steps.find(step => step.status === "waiting");
}

interface RowFacts {
  bots: readonly Bot[];
  state: Pick<Snapshot, "deliveries" | "artifacts" | "demo">;
  approvals: readonly TaskApproval[];
  now: number;
  zone: string;
}

export function jobRow(card: BoardCard, { bots, state, approvals, now, zone }: RowFacts): JobRow {
  const { thread, column, label } = card;
  const step = column === "needs" ? waitingStep(thread) : undefined;
  const bot = step?.item.recipient ?? card.hob;
  const name = botName(bots as Bot[], bot);
  const row = { key: thread.id, bot, hob: name, title: named(thread.title), to: threadPath(thread.id) };
  if (column === "needs") {
    const approval = thread.job ? approvals.find(task => task.id === thread.job!.task)
      : step?.approval ?? (step?.status === "uncertain" ? { state: "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN" as const } : undefined);
    // Nothing records when waiting began, so no figure is shown.
    return { ...row, tone: "attention", detail: words(label, requestCopy({ name, job: thread.job, approval, demo: state.demo }).heading), end: "" };
  }
  if (column === "progress") {
    const figure = card.percent !== undefined ? `${card.percent}%` : card.fraction?.replace("/", " of ");
    const age = boardAge(card.moved, now);
    const doing = card.step ?? (thread.state === "needs you" ? "Working" : capital(thread.state));
    return { ...row, tone: "running", detail: words(label, doing, figure && age), end: figure ?? age };
  }
  const ended = thread.ended ? endedWhen(thread.ended, now, zone) : "";
  if (thread.state === "done") return { ...row, detail: words(label, "Done", thread.job && handedOver(thread.job, state)), end: ended };
  return { ...row, tone: thread.state === "failed" ? "failed" : undefined, detail: words(label, thread.job?.error, ended), end: capital(thread.state) };
}

/** Whether a request on Home is about this job or shared-out work. */
function claims({ job, approval }: HomeRequest, thread: JobThread) {
  if (thread.job) return job?.id === thread.id || !!approval && approval.id === thread.job.task;
  return !!approval && !!thread.live?.steps.some(step => step.item.task_id === approval.id);
}

/** Questions and requests with no job link as Home links them. */
function requestRow({ key, bot, approval, question }: HomeRequest, { bots, state }: RowFacts): JobRow {
  const name = botName(bots as Bot[], bot);
  const row = { key, bot, hob: name, end: "", tone: "attention" as const };
  if (question !== undefined) return { ...row, title: `${name} has a question`, detail: [question || "A conversation needs your answer."], to: `/bots/${encodeURIComponent(bot)}` };
  const { heading, detail } = requestCopy({ name, approval, demo: state.demo });
  return { ...row, title: heading, detail: [detail], to: `/approvals/${encodeURIComponent(approval!.id)}` };
}

export interface JobListFacts extends RowFacts {
  state: RowFacts["state"] & Pick<Snapshot, "progress">;
  threads: readonly JobThread[];
  /** What Home says is waiting on the reader. */
  requests: readonly HomeRequest[];
  routines?: readonly RoutineHistory[];
  team?: string;
  time: BoardTime;
  /** "" is every hob. */
  hob: string;
}

/** The page's three lists, and what its filters leave out of them. */
export function jobList(facts: JobListFacts) {
  const { threads, requests, state, time, hob, now, zone } = facts;
  const all = boardColumns(threads, { time: "all", hob: "", progress: state.progress, now, zone });
  const needs: BoardCard[] = [], running: BoardCard[] = [], claimed = new Set<HomeRequest>();
  for (const card of [...all.needs, ...all.progress]) {
    const about = requests.filter(request => claims(request, card.thread));
    about.forEach(request => claimed.add(request));
    // A job Home no longer asks about has moved on.
    const column = about.length ? "needs" : card.thread.job && boardColumn(card.thread) === "needs" ? "progress" : card.column;
    (column === "needs" ? needs : running).push({ ...card, column });
  }
  const newest = (a: BoardCard, b: BoardCard) => b.thread.at - a.thread.at;
  const mine = (card: BoardCard) => boardHasHob(card.thread, hob);
  const rows = (cards: BoardCard[]) => cards.sort(newest).map(card => jobRow(card, facts));
  const loose = requests.filter(request => !claimed.has(request));
  const waiting = [...loose.filter(request => !hob || request.bot === hob).map(request => requestRow(request, facts)), ...rows(needs.filter(mine))];
  const done = all.done.filter(mine);
  const finished = done.filter(card => inBoardTime(card.thread, time, now, zone)).map(card => jobRow(card, facts));
  const progress = rows(running.filter(mine));
  const reminders = (facts.routines ?? []).filter(row => row.source === "commitment" && (!facts.team || row.team === facts.team) && (!hob || row.bot === hob))
    .flatMap(row => row.history.filter(run => ["done", "failed"].includes(run.outcome)).map(run => ({ row, run })));
  for (const { row, run } of reminders) {
    if (inBoardTime({ ended: Date.parse(run.at) }, time, now, zone)) finished.push({ key: `commitment:${row.id}`, bot: row.bot, hob: botName(facts.bots as Bot[], row.bot), title: row.title, to: `/bots/${encodeURIComponent(row.bot)}`, detail: [run.outcome === "done" ? "Done" : "Reminder failed. Check the hob’s chat receipt."], end: endedWhen(Date.parse(run.at), now, zone), tone: run.outcome === "failed" ? "failed" : undefined });
  }
  return {
    waiting, running: progress, finished,
    hidden: { waiting: loose.length + needs.length - waiting.length, running: running.length - progress.length, older: done.length + reminders.length - finished.length },
  };
}

const RUNS_SHOWN = 4;

/** The next runs of the team's schedules and bot routines. */
export function runList({ state, routines = [], team, bots, hob, now, zone }: {
  state: Snapshot; routines?: readonly RoutineHistory[]; team?: string; bots: readonly Bot[]; hob: string; now: number; zone: string;
}) {
  const runs = [
    ...comingUp(state, team).map(run => ({ key: run.id, bot: run.bot, title: run.title, often: cadenceShort(run), at: Date.parse(run.next) })),
    ...routines.filter(row => (row.source === "bot" || row.source === "commitment") && !row.paused && Number.isFinite(Date.parse(row.nextRun ?? "")) && (!team || !row.team || row.team === team))
      .map(row => ({ key: `bot:${row.id}`, bot: row.bot, title: row.title, often: row.source === "commitment" ? "Once" : "Bot routine", at: Date.parse(row.nextRun!) })),
  ].sort((a, b) => a.at - b.at);
  const mine = runs.filter(run => !hob || run.bot === hob);
  return {
    rows: mine.slice(0, RUNS_SHOWN).map((run): JobRow => ({ key: run.key, bot: run.bot, hob: botName(bots as Bot[], run.bot), title: named(run.title), to: "/schedules", detail: [run.often], end: runWhen(run.at, now, zone) })),
    hidden: runs.length - mine.length,
  };
}
