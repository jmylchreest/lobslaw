import type { Bot } from "../api";
import type { Desk } from "../frame/DeskProvider";
import { hobStatus, isActiveJob, type HobStatus } from "../hearth/presentation";
import { progressForHob, progressForWork, progressView, serverNow } from "../hearth/progress";
import { known } from "./standing";

const ORDER: HobStatus[] = ["Needs you", "Working", "Available", "Off duty"];

/** What one hob is doing, with the links that go with it. */
export function hobNow(bot: Bot, desk: Pick<Desk, "state" | "approvals" | "inbox" | "work" | "threads" | "taskRecords" | "read">, sessions: Parameters<typeof hobStatus>[3]) {
  const { state, approvals, inbox, work, threads, taskRecords, read } = desk;
  const sure = known(state, read);
  // A chat question, answered in the hob's conversation.
  const asking = sessions[bot.id]?.ask, question = asking ? (asking as { reason?: string }).reason ?? "" : undefined;
  const jobs = (state.jobs || []).filter(j => j.bot === bot.id);
  const request = jobs.find(j => j.state === "waiting");
  // A task approval with no job behind it still belongs to its hob.
  const ask = request ? undefined : inbox.otherApprovals.find(a => a.actor === `bot:${bot.id}`);
  const review = request || ask ? undefined : jobs.find(j => j.state === "uncertain");
  const active = jobs.find(j => j.state === "working") ?? jobs.find(isActiveJob);
  const delivery = inbox.entries.find(d => d.bot === bot.id && !d.archived);
  const next = (state.schedules || []).filter(s => s.bot === bot.id && !s.paused && Date.parse(s.next)).sort((x, y) => Date.parse(x.next) - Date.parse(y.next))[0];
  const status = hobStatus(bot, state, approvals, sessions, work);
  // A running job shows its own report; a conversation shows the hob's newest.
  const report = status === "Working" ? active ? progressForWork(state.progress, { job: active.id }) : progressForHob(state.progress, bot.id) : undefined;
  const progress = report && progressView(report, serverNow(state));
  // Work handed out in chat has a thread too.
  const handed = threads.filter(t => t.kind === "chat" && t.open && t.live?.steps.some(step => step.item.recipient === bot.id)).sort((x, y) => y.at - x.at)[0];
  const approval = request && taskRecords.find(t => t.id === request.task);
  // "Free" is a claim, made only when every read is in.
  const unsure = status !== "Available" || (sure.needsKnown && sure.runningKnown) ? undefined : sure.checking ? "Checking…" : "Couldn’t check if they’re free";
  return { bot, name: bot.display_name || bot.id, status, question, unsure, blind: !read.workspace, request, approval, ask, review, active, handed, delivery, next, progress, demo: state.demo };
}

export type HobNowView = ReturnType<typeof hobNow>;

/** Whoever needs you comes first, then the busy. */
export const byStatus = (a: HobNowView, b: HobNowView) => ORDER.indexOf(a.status) - ORDER.indexOf(b.status);

const WORDS = ["No", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten"];

export const hobsTitle = (count: number) =>
  count === 0 ? "No hobs live here yet" : count === 1 ? "One hob lives here" : `${WORDS[count] ?? count} hobs live here`;
