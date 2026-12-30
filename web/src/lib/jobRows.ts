import type { TaskApproval } from "../api";
import { boardAge, type BoardCard } from "../hearth/boardCards";
import { threadPath } from "../hearth/jobThreads";
import type { Job, Snapshot } from "../hearth/model";
import { DAY_MS, listTime, requestCopy } from "../hearth/presentation";
import { HOUR, MINUTE } from "../hearth/progress";

/** One job as the Jobs page lists it. */
export interface JobRow {
  key: string;
  bot: string;
  /** The hob's name, for screen readers; the portrait shows it. */
  hob: string;
  title: string;
  to: string;
  detail: string;
  end: string;
  tone?: "attention" | "running" | "failed";
}

const capital = (word: string) => word.replace(/^./, c => c.toUpperCase());
const words = (...parts: (string | false | undefined)[]) => parts.filter(Boolean).join(" · ");

/** How long something has waited, as "10 min". */
export function waited(since: number, now: number) {
  const age = Math.max(0, now - since);
  if (age < MINUTE) return "now";
  if (age < HOUR) return `${Math.floor(age / MINUTE)} min`;
  if (age < DAY_MS) return `${Math.floor(age / HOUR)} h`;
  const days = Math.floor(age / DAY_MS);
  return `${days} ${days === 1 ? "day" : "days"}`;
}

/** What a finished job handed over: a report with its formats, or a note. */
function handedOver(job: Job, state: Pick<Snapshot, "deliveries" | "artifacts">) {
  const delivery = state.deliveries?.find(d => d.id === job.delivery);
  if (!delivery) return;
  if (!delivery.artifact) return delivery.kind === "reminder" ? "Reminder" : delivery.kind === "update" ? "Update" : "Note";
  const version = state.artifacts?.find(a => a.id === delivery.artifact)?.versions.find(v => v.number === delivery.version);
  const formats = new Set(version?.files.map(file => file.format.toUpperCase()));
  return new Intl.ListFormat("en-GB").format(["Report", ...formats]);
}

export function jobRow(card: BoardCard, { name, state, approvals, now }: {
  name: string; state: Pick<Snapshot, "deliveries" | "artifacts" | "demo">; approvals: readonly TaskApproval[]; now: number;
}): JobRow {
  const { thread, column, label } = card;
  const row = { key: thread.id, bot: card.hob, hob: name, title: thread.title, to: threadPath(thread.id) };
  if (column === "needs") {
    const approval = thread.job ? approvals.find(task => task.id === thread.job!.task) : thread.live?.steps.find(step => step.approval)?.approval;
    return { ...row, tone: "attention", detail: words(label, requestCopy({ name, job: thread.job, approval, demo: state.demo }).heading),
      end: waited(Date.parse(approval?.createdAt ?? "") || thread.at, now) };
  }
  if (column === "progress") {
    const figure = card.percent !== undefined ? `${card.percent}%` : card.fraction?.replace("/", " of ");
    const age = boardAge(card.moved, now);
    return { ...row, tone: "running", detail: words(label, card.step ?? capital(thread.state), figure && age), end: figure ?? age };
  }
  const ended = thread.ended ? listTime(thread.ended, new Date(now)) : "";
  if (thread.state === "done") return { ...row, detail: words(label, "Done", thread.job && handedOver(thread.job, state)), end: ended };
  return { ...row, tone: thread.state === "failed" ? "failed" : undefined, detail: words(label, thread.job?.error, ended), end: capital(thread.state) };
}
