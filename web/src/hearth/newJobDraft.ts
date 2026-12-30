import { cutToBytes } from "./commandItems";
import { id, type Cadence, type Job } from "./model";
import { cadenceOptions, scheduleSuggestions } from "./schedule";

/** What New job holds: the text, and the chosen hob or "" for Auto. */
export interface JobDraft { text: string; bot: string }
/** Request IDs for jobs not yet known to have started, by what the person asked for. */
export type Attempts = Map<string, string>;
export const emptyDraft: JobDraft = { text: "", bot: "" };

/** Everything the New job page keeps; only what the person or a link set. */
export interface FormDraft extends JobDraft {
  title?: string; context?: string; filename?: string; formats?: string[];
  when?: Cadence | "now"; time?: string; date?: string; days?: number[]; zone?: string;
  /** The finished job these words came from. */
  from?: string;
}

const SCHEDULE_PARAMS = ["from", "example", "cadence", "schedule"];

/** What an address or a button brings to the form, or undefined when nothing arrives. */
export function arrival(query: URLSearchParams, handover: Partial<JobDraft> | undefined, { jobs, team, demo }: { jobs: Job[]; team?: string; demo?: boolean }): Partial<FormDraft> | undefined {
  if (!handover && ![...SCHEDULE_PARAMS, "outcome", "bot"].some(name => query.has(name))) return undefined;
  const source = jobs.find(job => job.id === query.get("from") && job.state === "delivered" && (!team || job.team === team));
  const example = scheduleSuggestions.find(suggestion => suggestion.title === query.get("example"));
  const cadence = cadenceOptions.find(option => option.value === query.get("cadence") && (!option.sampleOnly || demo))?.value;
  return {
    text: source
      ? demo ? source.outcome.replaceAll("[sample approval]", "").trim() : source.outcome
      : handover?.text || example?.outcome || query.get("outcome") || undefined,
    title: source?.title ?? example?.title,
    // Kept even if the hobs have not loaded yet.
    bot: source?.bot ?? handover?.bot ?? query.get("bot") ?? undefined,
    formats: source?.formats,
    from: source?.id,
    // Anything asking for a schedule opens as one, never as Now.
    when: cadence ?? example?.cadence ?? (SCHEDULE_PARAMS.some(name => query.has(name)) ? "daily" : undefined),
  };
}

/** The kept draft, under whatever has just arrived. */
export function openingDraft(kept: FormDraft, brought?: Partial<FormDraft>): FormDraft {
  if (!brought) return kept;
  const held: FormDraft = kept.text.trim() ? kept : emptyDraft;
  // New words make the old title and files stale.
  const base = brought.text ? { ...held, title: undefined, context: undefined, filename: undefined, from: undefined } : held;
  return { ...base, ...Object.fromEntries(Object.entries(brought).filter(([, value]) => value !== undefined)) };
}

/** The server's limit on a job's title (validateJob in internal/hearth/work.go). */
export const JOB_TITLE_MAX_BYTES = 180;
/** A job's title: its first line with words, within the server's limit. */
export const jobTitle = (text: string) => cutToBytes(text.trim().split(/\r?\n/)[0].trim(), JOB_TITLE_MAX_BYTES).trim();

/** One attempt is the same words, hob and team, with the words as they are sent. */
export const attemptKey = ({ text, bot, team }: { text: string; bot: string; team?: string }) => JSON.stringify([text.trim(), bot, team ?? ""]);

/** The request ID for what the person asked for. It stays the same until the job is known to have started, so the server never starts it twice. */
export function jobRequest(attempts: Attempts, asked: { text: string; bot: string; team?: string }) {
  const key = attemptKey(asked);
  const request = attempts.get(key) ?? id();
  attempts.set(key, request);
  return { request, started: () => attempts.delete(key) };
}

/** The job number the server names when a retry differs from what already started. */
export function alreadyStarted(error: unknown) {
  const number = /this request already started HOB-(\d+)/.exec((error as Error).message)?.[1];
  return number ? Number(number) : undefined;
}

/** The text after "/job" when that is the whole first word, else undefined. */
export const jobCommand = (text: string) => /^\/job(?:\s+([\s\S]*))?$/.exec(text.trim())?.slice(1).map(rest => rest ?? "")[0];
