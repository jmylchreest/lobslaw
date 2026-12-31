import type { TaskApproval } from "../api";
import type { Job } from "../hearth/model";
import { isSampleRequest, type InboxSummary } from "../hearth/presentation";

/** One thing waiting on the reader, as a Home card shows it. */
export interface HomeRequest { key: string; bot: string; job?: Job; approval?: TaskApproval; question?: string }

/** Those the approvals list cannot show come first, so they are never the ones left off. */
export function homeRequests(
  inbox: Pick<InboxSummary, "waiting" | "otherApprovals" | "prompts">,
  approvals: readonly TaskApproval[], reasons: Record<string, string | undefined>, demo: boolean,
): HomeRequest[] {
  const jobs = inbox.waiting.map(job => ({ key: `job:${job.id}`, bot: job.bot, job, approval: approvals.find(a => a.id === job.task) }));
  const unlisted = (entry: HomeRequest) => !entry.approval || isSampleRequest(entry.job, demo);
  return [
    ...inbox.prompts.map(bot => ({ key: `prompt:${bot.id}`, bot: bot.id, question: reasons[bot.id] ?? "" })),
    ...jobs.filter(unlisted),
    ...jobs.filter(entry => !unlisted(entry)),
    ...inbox.otherApprovals.map(approval => ({ key: `task:${approval.id}`, bot: approval.actor.replace(/^bot:/, ""), approval })),
  ];
}
