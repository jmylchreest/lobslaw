import { ApiError } from "../api";
import { id, type Job, type Snapshot } from "./model";
import { OTHER_VERSION } from "./prefQueue";

/** A refusal is an answer; anything else leaves it unknown whether the server acted. */
export const replyLost = (error: unknown) => !(error instanceof ApiError && error.status < 500);

/** The job a request started, not one Start again copied. */
export const startedAs = (jobs: Job[] | null | undefined, request: string | undefined) => request ? jobs?.find(job => job.request === request && !job.origin?.startsWith("retry:")) : undefined;

/** A save's request ID, and whether a reply to it was ever lost. */
export interface Saving { save?: string; unsure?: boolean }

/** Saves under one request ID, kept until the answer is known, so nothing is saved twice. "changed" means an earlier try saved other settings. */
export async function saveOnce(memory: Saving, { list, send, read, press }: {
  list: "schedules" | "monitors"; send: (request: string) => Promise<unknown>; read: () => Promise<Snapshot>; press: string;
}): Promise<"saved" | "changed"> {
  const again = !!memory.save, request = memory.save ??= id();
  const settled = <T,>(answer: T) => { delete memory.save; delete memory.unsure; return answer; };
  try {
    await send(request);
  } catch (error) {
    const now = await read().catch(() => undefined), held = now?.[list]?.some(item => item.request === request);
    if (replyLost(error)) {
      // After an earlier try, only the server can say which settings it holds.
      if (!again && held) return settled("saved");
      memory.unsure = true;
      throw new Error(`No reply, so it may have saved. Pressing ${press} again is safe.`);
    }
    if (held && (error as ApiError).status === 409) return settled("changed");
    // A node put back to an older version refuses the request ID itself.
    const older = !!now && !now.savesOnce;
    // Refusing this try says nothing about one whose reply was lost.
    if (memory.unsure) throw new Error(`Your earlier try may have saved, so check Schedules first. This one was refused: ${older ? "this page and this node are on different versions, so reload the page" : (error as Error).message}.`);
    throw older ? new Error(OTHER_VERSION) : error;
  }
  return settled("saved");
}
