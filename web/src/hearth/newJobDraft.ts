import { cutToBytes } from "./commandItems";
import { id, type JobInput } from "./model";

/** A job as last sent, and what makes another send the same job. */
export interface SentJob { key: string; job: JobInput & { request: string } }
/** What New job holds: the text, the chosen hob or "" for Auto, and the job as last sent. */
export interface JobDraft { text: string; bot: string; sent?: SentJob }
export const emptyDraft: JobDraft = { text: "", bot: "" };

/** The server's limit on a job's title (validateJob in internal/hearth/work.go). */
export const JOB_TITLE_MAX_BYTES = 180;
/** A job's title: its first line with words, within the server's limit. */
export const jobTitle = (text: string) => cutToBytes(text.trim().split(/\r?\n/)[0].trim(), JOB_TITLE_MAX_BYTES).trim();

/** What to send for a job: the last send again when nothing the person chose has changed, so the server starts it once. */
export function jobToSend(job: JobInput, sent?: SentJob): SentJob {
  const { context: _, ...chosen } = job;
  const key = JSON.stringify(chosen);
  return sent?.key === key ? sent : { key, job: { ...job, request: id() } };
}

/** The text after "/job" when that is the whole first word, else undefined. */
export const jobCommand = (text: string) => /^\/job(?:\s+([\s\S]*))?$/.exec(text.trim())?.slice(1).map(rest => rest ?? "")[0];

/** The draft Schedule for later put in router state, or an empty one for any other state. */
export function carriedJob(state: unknown): JobDraft {
  const job = (state as { job?: Partial<JobDraft> } | null | undefined)?.job;
  return { text: typeof job?.text === "string" ? job.text : "", bot: typeof job?.bot === "string" ? job.bot : "" };
}
