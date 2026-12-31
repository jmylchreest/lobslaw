import type { Kept } from "../lib/kept";
import { ApiError } from "../api";
import { id, type Job, type Snapshot } from "./model";
import { replyLost, startedAs } from "./sent";

/** A follow-up not yet known to have started. */
interface Attempt {
  request: string; text: string; target: string;
  /** A reply to it was lost. */
  unsure?: boolean;
  /** The reader was told that pressing again is safe. */
  safe?: boolean;
  /** A try without its ID was lost, so a repeat may start another. */
  unnamed?: boolean;
  /** What to tell the reader about it. */
  said?: string;
}

/** What a report's follow-up form holds, kept while the reader looks elsewhere. */
export interface FollowUp { text: string; target: string; sending?: boolean; attempts: Record<string, Attempt> }
export const noFollowUp: FollowUp = { text: "", target: "", attempts: {} };

/** One attempt is the same words, version and hob. */
const attemptKey = ({ text, target }: Pick<FollowUp, "text" | "target">, version: number) => JSON.stringify([version, text.trim(), target]);

export const attemptFor = (form: FollowUp, version: number): Attempt | undefined => form.attempts[attemptKey(form, version)];

const without = (attempts: FollowUp["attempts"], key: string) => Object.fromEntries(Object.entries(attempts).filter(([other]) => other !== key));

/** Forgets an attempt that started. Anything typed since it was sent stays. */
function settle(form: Kept<FollowUp>, key: string, { text, target }: Attempt) {
  form.set(now => ({ ...now, attempts: without(now.attempts, key), text: now.text.trim() === text && now.target === target ? "" : now.text }));
}

const startedWords = (job: Pick<Job, "number">) => `Your request has started as HOB-${job.number}.`;

/** Settles lost attempts whose job now shows. Returns what to say. */
export function settleStarted(form: Kept<FollowUp>, jobs: Job[] | null | undefined) {
  const said: string[] = [];
  for (const [key, attempt] of Object.entries(form.get().attempts)) {
    const job = attempt.unsure && startedAs(jobs, attempt.request);
    if (!job) continue;
    settle(form, key, attempt);
    said.push(startedWords(job));
  }
  return said.join(" ") || undefined;
}

/** This form is always valid and small, so only its ID can cause this. */
const refusedID = (error: unknown) => error instanceof ApiError && error.message === "invalid or oversized request";

const inShort = (text: string) => {
  const letters = [...text.replace(/\s+/g, " ")];
  return `“${letters.length > 50 ? `${letters.slice(0, 49).join("").trim()}…` : letters.join("")}”`;
};

/** Sends the form once. Returns what to say, unless the form does. */
export async function sendFollowUp(form: Kept<FollowUp>, { version, once, shows, post, read }: {
  version: number;
  /** Whether the server takes request IDs. */
  once: boolean;
  /** The version whose form is on screen, if any. */
  shows: () => number | undefined;
  post: (body: object) => Promise<{ job?: Job }>;
  read: () => Promise<Snapshot>;
}): Promise<string | undefined> {
  const { text: typed, target } = form.get(), text = typed.trim(), key = attemptKey({ text, target }, version);
  const attempt: Attempt = { ...(form.get().attempts[key] ?? { request: id(), text, target }), said: undefined };
  // Once promised, a repeat never goes without its ID.
  const named = once || attempt.safe;
  const keep = (change: Partial<Attempt>) => form.set(now => ({ ...now, attempts: { ...now.attempts, [key]: { ...attempt, ...change } } }));
  // The note belongs to these words, so say it aloud if they have gone.
  const elsewhere = () => attemptKey(form.get(), shows() ?? NaN) !== key;
  const unclear = `No clear answer to ${inShort(text)}, so check Jobs before sending it again.`;
  const press = target ? "Hand off" : "Ask for changes";
  const queued = target ? "Handoff queued." : "Revision queued. It will appear in Files.";
  form.set(now => ({ ...now, sending: true }));
  keep({});
  try {
    const { job } = await post({ action: target ? "handoff" : "revise", version, text, bot: target, ...(named && { request: attempt.request }) });
    settle(form, key, attempt);
    return attempt.unsure && job ? startedWords(job) : queued;
  } catch (error) {
    const now = await read().catch(() => undefined);
    // Its job showed meanwhile, and the reader was told.
    if (!form.get().attempts[key]) return undefined;
    if (startedAs(now?.jobs, attempt.request)) {
      settle(form, key, attempt);
      return queued;
    }
    // A node put back to an older version refuses the request ID itself.
    const older = named && (refusedID(error) || !!now && !now.followsOnce);
    const why = older ? "an older node answered" : (error as Error).message;
    if (replyLost(error)) {
      const unnamed = attempt.unnamed || !named, safe = !unnamed && !older;
      keep({ unsure: true, safe, unnamed, said: `No reply, so it may have started. ${safe ? `Pressing ${press} again is safe.` : `Check Jobs before pressing ${press} again.`}` });
      return elsewhere() ? unclear : undefined;
    }
    // Refusing this try says nothing about one whose reply was lost.
    if (attempt.unsure) {
      keep({ safe: attempt.safe && !older, said: `Your earlier try may have started, so check Jobs first. This one was refused: ${why}.` });
      return elsewhere() ? `${unclear} The last try was refused: ${why}.` : undefined;
    }
    if (elsewhere()) return `${inShort(text)} was refused: ${why}.`;
    return older ? `Not sent, because an older node answered. Press ${press} again.` : why;
  } finally {
    form.set(now => ({ ...now, sending: false }));
  }
}
