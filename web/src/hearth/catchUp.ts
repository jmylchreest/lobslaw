import { api, type Bot, type InboxItem, type TaskApproval } from "../api";
import { sourceSubject } from "../sourceBlocks";
import { hearthApi, type Snapshot } from "./model";
import { needsReview } from "./presentation";

const day = 24 * 60 * 60 * 1000;
const activityLimit = 200;
const approvalPageLimit = 20;

export type BriefingSource = "workspace" | "approvals" | "activity";
export interface BriefingData {
  workspace?: Snapshot;
  approvals: TaskApproval[];
  activity: InboxItem[];
  issues: Partial<Record<BriefingSource, "unavailable" | "partial">>;
  checkedAt: number;
}

export async function loadCatchUp(signal: AbortSignal): Promise<BriefingData> {
  const [workspace, approvals, activity] = await Promise.allSettled([
    hearthApi.get<Snapshot>("", signal),
    loadApprovals(signal),
    api.activity(activityLimit, signal),
  ]);
  const issues: BriefingData["issues"] = {};
  if (workspace.status === "rejected") issues.workspace = "unavailable";
  if (approvals.status === "rejected") issues.approvals = "unavailable";
  else if (approvals.value.partial) issues.approvals = "partial";
  if (activity.status === "rejected") issues.activity = "unavailable";
  else if (activity.value.length >= activityLimit) issues.activity = "partial";
  return {
    workspace: workspace.status === "fulfilled" ? workspace.value : undefined,
    approvals: approvals.status === "fulfilled" ? approvals.value.records : [],
    activity: activity.status === "fulfilled" ? activity.value : [],
    issues,
    checkedAt: Date.now(),
  };
}

function newest<T extends { revision?: string | number }>(rows: readonly T[], key: (row: T) => string) {
  const latest = new Map<string, T>();
  for (const row of rows) {
    const prior = latest.get(key(row));
    if (!prior || BigInt(row.revision ?? 0) >= BigInt(prior.revision ?? 0)) latest.set(key(row), row);
  }
  return [...latest.values()];
}

/** The workshop as the page last polled it, completed by the last full catch-up: a record keeps its newest revision from either. */
export function mergeBriefing(live: BriefingData, fetched?: BriefingData): BriefingData {
  if (!fetched) return live;
  return {
    ...live,
    approvals: newest([...fetched.approvals, ...live.approvals], row => row.id),
    activity: newest([...fetched.activity, ...live.activity], item => `${item.recipient}:${item.id}`),
    issues: fetched.issues,
  };
}

async function loadApprovals(signal: AbortSignal) {
  const records: TaskApproval[] = [];
  const seen = new Set<string>();
  let after = "";
  for (let page = 0; page < approvalPageLimit; page++) {
    try {
      const result = await api.taskApprovals(after, signal);
      records.push(...(result.records ?? []));
      if (!result.nextAfterId) return { records, partial: false };
      after = result.nextAfterId;
      if (seen.has(after)) break;
      seen.add(after);
    } catch (error) {
      if (page === 0 || signal.aborted) throw error;
      break;
    }
  }
  return { records, partial: true };
}

export type BriefingSection = "needs" | "finished" | "underway";
export interface BriefingItem {
  id: string;
  title: string;
  bot: string;
  status: string;
  to: string;
  action: string;
  at: number;
  /** The workspace job and task record behind a request, so a surface can offer its review. */
  job?: string;
  task?: string;
}
interface Candidate extends BriefingItem { section: BriefingSection; rank: number }
export interface BriefingPrompt { id: string; bot: string; reason: string }

const taskState = (state: TaskApproval["state"]) => state.replace("TASK_APPROVAL_STATE_", "");
const timestamp = (date?: string) => Date.parse(date ?? "") || 0;
const jobPath = (id: string) => `/jobs/${encodeURIComponent(id)}`;
const taskPath = (id: string) => `/approvals/${encodeURIComponent(id)}`;
const botPath = (id: string) => `/bots/${encodeURIComponent(id)}`;
const reportPath = (id: string, version: number) => `/artifacts/${encodeURIComponent(id)}?version=${version}`;
const approvalStatus = (state: string) => state === "OUTCOME_UNKNOWN" ? "Outcome uncertain" : "Needs approval";

export function summarizeCatchUp(data: BriefingData, bots: readonly Pick<Bot, "id">[], team: string | undefined, prompts: BriefingPrompt[] = []) {
  const botIDs = new Set(bots.map(bot => bot.id));
  const inWorkshop = (row: { bot: string; team: string }) => botIDs.has(row.bot) && (team === undefined || row.team === team);
  const jobs = (data.workspace?.jobs ?? []).filter(inWorkshop);
  const deliveries = (data.workspace?.deliveries ?? []).filter(inWorkshop);
  const artifacts = (data.workspace?.artifacts ?? []).filter(inWorkshop);
  const approvals = new Map(data.approvals.filter(row => row.actor.startsWith("bot:") && botIDs.has(row.actor.slice(4))).map(row => [row.id, row]));
  const jobsByTask = new Map(jobs.filter(job => job.task && job.task !== "sample").map(job => [job.task, job]));
  const jobsByDelivery = new Map(jobs.filter(job => job.delivery).map(job => [job.delivery, job.id]));
  const candidates = new Map<string, Candidate>();
  const withinDay = (at: number) => at >= data.checkedAt - day && at <= data.checkedAt;
  const add = (item: Candidate) => {
    const prior = candidates.get(item.id);
    if (!prior || item.rank > prior.rank || (item.rank === prior.rank && item.at > prior.at)) candidates.set(item.id, item);
  };

  for (const approval of approvals.values()) {
    const job = jobsByTask.get(approval.id);
    const state = taskState(approval.state);
    const common = {
      id: job ? `job:${job.id}` : `task:${approval.id}`,
      title: job?.title || sourceSubject(approval.operation?.summary || approval.operation?.action || "") || "Assigned work",
      bot: approval.actor.slice(4), to: taskPath(approval.id), at: timestamp(approval.createdAt), job: job?.id, task: approval.id,
    };
    if (state === "WAITING" || state === "OUTCOME_UNKNOWN") {
      add({ ...common, section: "needs", rank: 5, status: approvalStatus(state), action: "Review request" });
    } else if (state === "READY" || state === "RUNNING" || state === "RESUMING") {
      add({ ...common, section: "underway", rank: 4, status: state === "READY" ? "Queued" : "Working", action: "View task" });
    }
  }

  for (const job of jobs) {
    if (job.task && approvals.has(job.task)) continue; // The approval record has the current execution state.
    const common = { id: `job:${job.id}`, title: job.title, bot: job.bot, at: timestamp(job.created), job: job.id, task: job.task };
    if (needsReview(job)) {
      const to = job.task && !data.workspace?.demo ? taskPath(job.task) : jobPath(job.id);
      add({ ...common, section: "needs", rank: 5, status: job.state === "uncertain" ? "Outcome uncertain" : "Needs approval", to, action: "Review request" });
    } else if (["queued", "admitted", "working"].includes(job.state)) {
      add({ ...common, section: "underway", rank: 3, status: job.state === "working" ? "Working" : "Queued", to: jobPath(job.id), action: "View job" });
    }
  }

  const artifactByID = new Map(artifacts.map(artifact => [artifact.id, artifact]));
  for (const delivery of deliveries) {
    const at = timestamp(delivery.date);
    if (!withinDay(at) || (delivery.kind !== "result" && !delivery.artifact)) continue;
    const artifact = delivery.artifact ? artifactByID.get(delivery.artifact) : undefined;
    const version = artifact?.versions.find(v => v.number === delivery.version);
    const job = delivery.job || jobsByDelivery.get(delivery.id) || version?.job;
    const id = job ? `job:${job}` : artifact && version ? `report:${artifact.id}:${version.number}` : `delivery:${delivery.id}`;
    add({ id, section: "finished", rank: 2, title: delivery.title, bot: delivery.bot, at, status: "Delivered",
      to: artifact && version ? reportPath(artifact.id, version.number) : `/inbox/${encodeURIComponent(delivery.id)}`,
      action: artifact && version ? "Read report" : "Read delivery" });
  }
  for (const artifact of artifacts) {
    for (const version of artifact.versions) {
      const at = timestamp(version.date);
      if (!withinDay(at)) continue;
      add({ id: version.job ? `job:${version.job}` : `report:${artifact.id}:${version.number}`, section: "finished", rank: 1,
        title: artifact.title, bot: artifact.bot, at, status: "Delivered", to: reportPath(artifact.id, version.number), action: "Read report" });
    }
  }

  for (const item of data.activity) {
    if (!botIDs.has(item.recipient) || !["task", "question"].includes(item.kind)) continue;
    const job = jobsByTask.get(item.task_id);
    const approval = item.task_id ? approvals.get(item.task_id) : undefined;
    const id = job ? `job:${job.id}` : item.task_id ? `task:${item.task_id}` : `work:${item.id}`;
    const title = sourceSubject(item.subject) || "Assigned work";
    const to = item.task_id ? taskPath(item.task_id) : `${botPath(item.recipient)}?work=${encodeURIComponent(item.id)}`;
    if (item.status === "done" && item.result?.trim() && !item.sender.startsWith("schedule:") && withinDay(timestamp(item.completed_at)) && (!approval || taskState(approval.state) === "COMPLETED")) {
      add({ id, section: "finished", rank: 0, title, bot: item.recipient, status: "Finished", to, action: "Read result", at: timestamp(item.completed_at) });
    } else if (!approval && !job && (item.status === "pending" || item.status === "claimed")) {
      add({ id, section: "underway", rank: 0, title, bot: item.recipient, status: item.status === "claimed" ? "Working" : "Queued", to, action: "View work", at: timestamp(item.created_at) });
    }
  }

  for (const prompt of prompts) {
    if (!botIDs.has(prompt.bot)) continue;
    add({ id: `prompt:${prompt.id}`, section: "needs", rank: 6, title: prompt.reason || "A conversation needs your answer", bot: prompt.bot,
      status: "Needs your answer", to: botPath(prompt.bot), action: "Open conversation", at: data.checkedAt });
  }

  const sections: Record<BriefingSection, BriefingItem[]> = { needs: [], finished: [], underway: [] };
  for (const item of candidates.values()) sections[item.section].push(item);
  for (const items of Object.values(sections)) items.sort((a, b) => b.at - a.at || a.id.localeCompare(b.id));
  // Keep the deliverables easy to find even after a burst of inline handoffs.
  sections.finished.sort((a, b) => Number(b.status === "Delivered") - Number(a.status === "Delivered"));
  return sections;
}
