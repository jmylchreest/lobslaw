import { cutToBytes } from "./commandItems";
import { ApiError } from "../api";
import { id, type JobInput } from "./model";

/** What New job holds: the text, and the chosen hob or "" for Auto. */
export interface JobDraft { text: string; bot: string }
/** Jobs sent whose outcome is unknown, by what the person asked for. */
export type Attempts = Map<string, JobInput & { request: string }>;
export const emptyDraft: JobDraft = { text: "", bot: "" };

/** The server's limit on a job's title (validateJob in internal/hearth/work.go). */
export const JOB_TITLE_MAX_BYTES = 180;
/** A job's title: its first line with words, within the server's limit. */
export const jobTitle = (text: string) => cutToBytes(text.trim().split(/\r?\n/)[0].trim(), JOB_TITLE_MAX_BYTES).trim();

/** What to send when the person asks for a job: an earlier send of the same request whose outcome is unknown goes again exactly as it was, so the server starts it once. */
export function jobAttempt(attempts: Attempts, asked: { text: string; bot: string; team?: string }, job: JobInput) {
  const key = JSON.stringify([asked.text, asked.bot, asked.team ?? ""]);
  const sent = attempts.get(key) ?? { ...job, request: id() };
  attempts.set(key, sent);
  // Forgotten once the server has answered: it started the job, or refused it without starting it. A conflict means it was accepted.
  const settle = (error?: unknown) => { if (!error || error instanceof ApiError && error.status >= 400 && error.status < 500 && error.status !== 409) attempts.delete(key); };
  return { sent, settle };
}

/** The text after "/job" when that is the whole first word, else undefined. */
export const jobCommand = (text: string) => /^\/job(?:\s+([\s\S]*))?$/.exec(text.trim())?.slice(1).map(rest => rest ?? "")[0];

/** The draft Schedule for later put in router state, or an empty one for any other state. */
export function carriedJob(state: unknown): JobDraft {
  const job = (state as { job?: Partial<JobDraft> } | null | undefined)?.job;
  return { text: typeof job?.text === "string" ? job.text : "", bot: typeof job?.bot === "string" ? job.bot : "" };
}
