import { cutToBytes } from "./commandItems";
import { id, type Cadence } from "./model";

/** What New job holds: the text, and the chosen hob or "" for Auto. */
export interface JobDraft { text: string; bot: string }
/** Request IDs for jobs not yet known to have started, by what the person asked for. */
export type Attempts = Map<string, string>;
export const emptyDraft: JobDraft = { text: "", bot: "" };

/** Everything the New job page keeps; only what the person or a link set. */
export interface FormDraft extends JobDraft {
  title?: string; context?: string; filename?: string; formats?: string[];
  when?: Cadence | "now"; time?: string; date?: string; days?: number[]; zone?: string;
}

/** What the page opens with: the kept draft, under whatever a link or button brought. */
export function openingDraft(kept: FormDraft, brought: Partial<FormDraft>): FormDraft {
  const held: FormDraft = kept.text.trim() ? kept : emptyDraft;
  // New words make the old title and files stale.
  const base = brought.text ? { ...held, title: undefined, context: undefined, filename: undefined } : held;
  return { ...base, ...Object.fromEntries(Object.entries(brought).filter(([, value]) => value !== undefined)) };
}

/** The server's limit on a job's title (validateJob in internal/hearth/work.go). */
export const JOB_TITLE_MAX_BYTES = 180;
/** A job's title: its first line with words, within the server's limit. */
export const jobTitle = (text: string) => cutToBytes(text.trim().split(/\r?\n/)[0].trim(), JOB_TITLE_MAX_BYTES).trim();

/** The request ID for what the person asked for. It stays the same until the job is known to have started, so the server never starts it twice. */
export function jobRequest(attempts: Attempts, asked: { text: string; bot: string; team?: string }) {
  const key = JSON.stringify([asked.text, asked.bot, asked.team ?? ""]);
  const request = attempts.get(key) ?? id();
  attempts.set(key, request);
  return { request, started: () => attempts.delete(key) };
}

/** The text after "/job" when that is the whole first word, else undefined. */
export const jobCommand = (text: string) => /^\/job(?:\s+([\s\S]*))?$/.exec(text.trim())?.slice(1).map(rest => rest ?? "")[0];

/** The text and hob a button put in router state. */
export function carriedJob(state: unknown): Partial<JobDraft> {
  const job = (state as { job?: Partial<JobDraft> } | null | undefined)?.job;
  return {
    ...(typeof job?.text === "string" && job.text && { text: job.text }),
    ...(typeof job?.bot === "string" && { bot: job.bot }),
  };
}
