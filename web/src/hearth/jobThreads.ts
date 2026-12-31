import type { TaskApproval } from "../api";
import type { ChatMessage } from "../components/ChatSessions";
import type { MessageFile } from "../uploads";
import { jobStepTitle, liveJobStatus, type LiveJob, type LiveJobStatus } from "./liveJobs";
import type { Delivery, Job, JobReply, Progress } from "./model";
import { progressForWork } from "./progress";

/** Rows the channel list shows under Job threads; the rest are on Jobs. */
export const JOB_THREAD_ROWS = 6;
/** How long a finished job stays in the channel list. */
export const FINISHED_THREAD_MS = 24 * 60 * 60_000;
/** The sample workshop's marker in a request, which sample.go leaves out of its results. */
const SAMPLE_MARKER = "[sample approval]";

/** How a thread row is coloured: waiting on you, in progress, or finished. */
export type ThreadTone = "attention" | "working" | "done";

/** One job's thread: a Hearth job, or work the lead hob handed out from a chat turn. */
export interface JobThread {
  /** The Hearth job's ID, or the ID of the chat turn that started the work. */
  id: string;
  kind: "job" | "chat";
  /** The server's lasting number for a Hearth job; work started in chat has none. */
  number?: number;
  title: string;
  /** The hob a reply goes to: the job's own hob, or the lead for work started in chat. */
  bot: string;
  tone: ThreadTone;
  /** Words for the state, since the number's colour is the only visual difference between working and waiting. */
  state: string;
  needs: number;
  at: number;
  ended?: number;
  open: boolean;
  job?: Job;
  live?: LiveJob;
}

const jobStates: Record<string, string> = {
  queued: "queued", admitted: "queued", working: "working", waiting: "needs you", uncertain: "needs you",
  delivered: "done", failed: "failed", cancelled: "stopped", denied: "denied",
};
const liveStates: Record<LiveJobStatus, string> = {
  queued: "queued", working: "working", tracked: "working", waiting: "needs you", uncertain: "needs you", done: "done", failed: "failed", stopped: "stopped",
};
const finished = new Set(["done", "failed", "stopped", "denied"]);
const tone = (state: string): ThreadTone => state === "needs you" ? "attention" : finished.has(state) ? "done" : "working";
const time = (value?: string) => Date.parse(value ?? "") || 0;

/** The server's end time, else the last delivery, else unknown. */
const jobEnded = (job: Job, own: readonly Delivery[]) => time(job.ended) || Math.max(0, ...own.map(d => time(d.date))) || undefined;
const jobDeliveries = (job: Job, deliveries: readonly Delivery[]) => deliveries.filter(d => d.id === job.delivery || d.job === job.id || !!job.task && d.task === job.task);

/** A Hearth job's number with the prefix messages use, or nothing for work started in chat. */
export const threadLabel = (thread: Pick<JobThread, "number">) => thread.number ? `HOB-${thread.number}` : undefined;

/** How a thread is named in a sentence: its number, or its title when it has none. */
export const threadName = (thread: Pick<JobThread, "number" | "title">) => threadLabel(thread) ?? thread.title;

/** A hob-written title as plain text: format controls other than ZWJ and ZWNJ, and line or paragraph separators, become spaces, so none can reorder or split what is shown around it. */
export const safeTitle = (title: string) => title.replace(/(?![\u200C\u200D])[\p{Cf}\p{Zl}\p{Zp}]/gu, " ");

/** Every job thread the browser can see, in start order; work started in chat takes its first step's title, which every page knows. */
export function jobThreads({ jobs, live, lead, deliveries }: {
  jobs: readonly Job[];
  live: readonly LiveJob[];
  lead?: string;
  deliveries: readonly Delivery[];
}): JobThread[] {
  const threads: JobThread[] = [
    ...jobs.map(job => {
      const state = jobStates[job.state] ?? job.state;
      return { id: job.id, kind: "job" as const, number: job.number, title: safeTitle(job.title), bot: job.bot, tone: tone(state), state, needs: state === "needs you" ? 1 : 0,
        at: time(job.created), ended: finished.has(state) ? jobEnded(job, jobDeliveries(job, deliveries)) : undefined, open: !finished.has(state), job };
    }),
    ...(lead ? live : []).map(work => {
      const state = liveStates[liveJobStatus(work.steps)];
      const first = work.steps[0];
      return { id: work.id, kind: "chat" as const, title: first ? safeTitle(jobStepTitle(first)) : "Work from the main chat", bot: lead!, tone: tone(state), state,
        needs: work.steps.filter(step => step.status === "waiting" || step.status === "uncertain").length,
        at: work.at, ended: finished.has(state) ? Math.max(work.at, ...work.steps.map(step => time(step.item.completed_at))) : undefined, open: !finished.has(state), live: work };
    }),
  ];
  return threads.sort((a, b) => a.at - b.at || a.id.localeCompare(b.id));
}

/** Every job, finished ones of any age included. */
export const ALL_JOBS_PATH = "/jobs?time=all";

/** A thread's address in the console. */
export const threadPath = (id: string) => `/threads/${encodeURIComponent(id)}`;

const toneOrder: Record<ThreadTone, number> = { attention: 0, working: 1, done: 2 };
/** Waiting on you first, then working, then finished; newest first within each. */
export const threadOrder = (a: JobThread, b: JobThread) => toneOrder[a.tone] - toneOrder[b.tone] || b.at - a.at;

/** What the channel list shows: open threads, then the day's finished ones, in thread order. */
export function channelThreads(threads: readonly JobThread[], now: number, limit = JOB_THREAD_ROWS) {
  return threads.filter(thread => thread.open || now - (thread.ended ?? thread.at) < FINISHED_THREAD_MS).sort(threadOrder).slice(0, limit);
}

/** Where a reply from a thread goes: a Hearth job's own hob with the job attached, or the lead's conversation for work started in chat. */
export const replyRoute = (thread: Pick<JobThread, "kind" | "id" | "bot">): { bot: string; job?: string } =>
  thread.kind === "job" ? { bot: thread.bot, job: thread.id } : { bot: thread.bot };

type SendTurn = (bot: string, text: string, name: string, uploadIDs?: string[], files?: MessageFile[], report?: undefined, job?: string, from?: string) => Promise<void>;

/** What one thread's unsent words and files are kept under. */
export const threadDraftKey = (thread: Pick<JobThread, "id">) => `job:${thread.id}`;

/** Sends the reader's message from a thread along its reply route; it only talks to the hob, and never answers a request. */
export function sendReply(send: SendTurn, thread: Pick<JobThread, "kind" | "id" | "bot">, text: string, name: string, uploadIDs: string[] = [], files: MessageFile[] = []) {
  const route = replyRoute(thread);
  return send(route.bot, text, name, uploadIDs, files, undefined, route.job, threadDraftKey(thread));
}

/** A change a thread notes in words: a hob taking the job, starting or finishing a step, or stopping. */
export type ThreadEvent = "assigned" | "handed" | "finished" | "stopped" | "failed" | "denied";
/** One entry in a thread's timeline. */
export type ThreadEntry =
  | { kind: "request"; key: string; at: number; text?: string }
  | { kind: "step"; key: string; at: number; bot: string; event: ThreadEvent; title?: string; untimed?: boolean }
  | { kind: "progress"; key: string; at: number; entry: Progress }
  | { kind: "permission"; key: string; at: number; bot: string; job?: Job; approval?: TaskApproval }
  | { kind: "delivery"; key: string; at: number; delivery: Delivery }
  | { kind: "said"; key: string; at: number; message?: ChatMessage; from: "me" | "bot"; reply?: JobReply };

// Things that share a moment read in the order they happen: the request, who took it, progress, the request for permission, results, then talk.
const rank: Record<ThreadEntry["kind"], number> = { request: 0, step: 1, progress: 2, permission: 3, delivery: 4, said: 5 };
const eventRank: Record<ThreadEvent, number> = { assigned: 0, handed: 0, finished: 1, stopped: 1, failed: 1, denied: 1 };
const stepRank = (entry: ThreadEntry) => entry.kind === "step" ? eventRank[entry.event] : 0;
const byTime = (a: ThreadEntry, b: ThreadEntry) => a.at - b.at || rank[a.kind] - rank[b.kind] || stepRank(a) - stepRank(b) || a.key.localeCompare(b.key);
const endState: Partial<Record<string, ThreadEvent>> = { delivered: "finished", failed: "failed", cancelled: "stopped", denied: "denied" };

/** The reader's messages about a job and the hob's answers, from the hob's conversation: those the job records as replies and any just sent from the thread. */
function replies(job: Job, messages: readonly ChatMessage[]): ThreadEntry[] {
  const used = new Set<string>();
  const entries: ThreadEntry[] = [];
  const answers = (turn: string | undefined, id: string, at: number) => {
    for (const answer of messages) {
      if (answer.from !== "bot" || answer.debugOnly || used.has(answer.id)) continue;
      if (answer.id !== `reply-${id}` && !(turn && answer.durableTurnId === turn)) continue;
      used.add(answer.id);
      entries.push({ kind: "said", key: answer.id, at: at + 1, message: answer, from: "bot" });
    }
  };
  for (const reply of job.replies ?? []) {
    // A restarted job is a copy, replies and all.
    if (time(reply.at) < time(job.created)) continue;
    const message = messages.find(m => !used.has(m.id) && m.from === "me" && (m.id === `message-${reply.id}` || !!m.durableTurnId && m.durableTurnId === reply.turn));
    if (message) used.add(message.id);
    const at = time(reply.at);
    entries.push({ kind: "said", key: `asked-${reply.id}`, at, message, from: "me", reply });
    answers(reply.turn, reply.id, at);
  }
  for (const message of messages) {
    if (message.from !== "me" || message.job !== job.id || used.has(message.id)) continue;
    used.add(message.id);
    entries.push({ kind: "said", key: message.id, at: message.at, message, from: "me" });
    answers(message.durableTurnId, message.id.replace(/^message-/, ""), message.at);
  }
  return entries;
}

/** A Hearth job's thread in order: its request, who took it, the latest progress, any request waiting on you, deliveries and replies. */
export function hearthJobEntries({ job, deliveries, progress, approvals, messages, demo }: {
  job: Job;
  deliveries: readonly Delivery[];
  progress?: readonly Progress[] | null;
  approvals: readonly TaskApproval[];
  messages: readonly ChatMessage[];
  demo?: boolean;
}): ThreadEntry[] {
  const created = time(job.created);
  const entries: ThreadEntry[] = [
    { kind: "request", key: "request", at: created, text: (demo ? job.outcome.replaceAll(SAMPLE_MARKER, "") : job.outcome).trim() },
    { kind: "step", key: "assigned", at: created, bot: job.bot, event: "assigned" },
  ];
  const latest = progressForWork(progress, { job: job.id, tasks: job.task ? [job.task] : [] });
  if (latest && !endState[job.state]) entries.push({ kind: "progress", key: "progress", at: Math.max(created, time(latest.updated)), entry: latest });
  const approval = approvals.find(task => task.id === job.task);
  if ((job.state === "waiting" || job.state === "uncertain") && job.task) {
    entries.push({ kind: "permission", key: `permission-${job.task}`, at: Math.max(created, time(approval?.createdAt)), bot: job.bot, job, approval });
  }
  const own = jobDeliveries(job, deliveries);
  for (const delivery of own) entries.push({ kind: "delivery", key: `delivery-${delivery.id}`, at: time(delivery.date), delivery });
  const ended = endState[job.state];
  if (ended) {
    // The server posts the closing delivery under the job's own ID.
    const result = own.find(d => d.id === (job.delivery || job.id));
    const at = result ? time(result.date) - 1 : jobEnded(job, own);
    entries.push({ kind: "step", key: "ended", at: at ?? created, untimed: at === undefined, bot: job.bot, event: ended });
  }
  entries.push(...replies(job, messages));
  return entries.sort(byTime);
}

/** Work the lead handed out from chat, in order: the reader's request, each handoff and finish, the latest progress, requests waiting on you and deliveries. */
export function chatWorkEntries({ live, request, deliveries, progress }: {
  live: LiveJob;
  request?: string;
  deliveries: readonly Delivery[];
  progress?: readonly Progress[] | null;
}): ThreadEntry[] {
  const entries: ThreadEntry[] = [{ kind: "request", key: "request", at: live.at, text: request }];
  const tasks = live.steps.flatMap(step => step.item.task_id ? [step.item.task_id] : []);
  const done = new Set(live.steps.flatMap(step => finished.has(liveStates[step.status]) && step.item.task_id ? [step.item.task_id] : []));
  for (const step of live.steps) {
    const title = safeTitle(jobStepTitle(step));
    const started = time(step.item.created_at) || live.at;
    entries.push({ kind: "step", key: `handed-${step.item.id}`, at: started, bot: step.item.recipient, event: "handed", title });
    const ended = step.status === "done" ? "finished" : step.status === "failed" ? "failed" : step.status === "stopped" ? "stopped" : undefined;
    if (ended) entries.push({ kind: "step", key: `ended-${step.item.id}`, at: Math.max(time(step.item.completed_at), started), bot: step.item.recipient, event: ended, title });
    if ((step.status === "waiting" || step.status === "uncertain") && step.approval) {
      entries.push({ kind: "permission", key: `permission-${step.approval.id}`, at: time(step.approval.createdAt) || time(step.item.created_at), bot: step.item.recipient, approval: step.approval });
    }
  }
  const over = live.steps.every(step => finished.has(liveStates[step.status]));
  const latest = over ? undefined : progressForWork(progress?.filter(entry => !entry.task || !done.has(entry.task)), { turn: live.id, tasks });
  if (latest) entries.push({ kind: "progress", key: "progress", at: Math.max(live.at, time(latest.updated)), entry: latest });
  for (const delivery of deliveries) {
    if (delivery.turn === live.id || !!delivery.task && tasks.includes(delivery.task)) entries.push({ kind: "delivery", key: `delivery-${delivery.id}`, at: time(delivery.date), delivery });
  }
  return entries.sort(byTime);
}

/** What the reader asked in each turn of a conversation, keyed by the turn, so a thread for work started in chat opens with the request. */
export function chatRequests(messages: readonly ChatMessage[]) {
  return new Map(messages.filter(m => m.from === "me" && m.durableTurnId && !m.debugOnly).map(m => [m.durableTurnId!, m.text.replace(/^\/task\b\s*/, "").replace(/\s+/g, " ").trim()]));
}
