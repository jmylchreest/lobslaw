import { ApiError } from "../api";
import { id, type Job, type Snapshot } from "./model";
import { OTHER_VERSION } from "./prefQueue";

/** A refusal is an answer; otherwise the server may have acted. */
export const replyLost = (error: unknown) => !(error instanceof ApiError && error.status < 500);

/** The job a request started, not one Start again copied. */
export const startedAs = (jobs: Job[] | null | undefined, request: string | undefined) => request ? jobs?.find(job => job.request === request && !job.origin?.startsWith("retry:")) : undefined;

/** `unsure`: a reply to this save was once lost. */
export interface Saving { save?: string; unsure?: boolean }

/** One ID until answered, saving once. "changed": earlier try saved otherwise. */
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
      // After an earlier try, only the server knows what it holds.
      if (!again && held) return settled("saved");
      memory.unsure = true;
      throw new Error(`No reply, so it may have saved. Pressing ${press} again is safe.`);
    }
    if (held && (error as ApiError).status === 409) return settled("changed");
    // A node rolled back to an older version refuses request IDs.
    const older = !!now && !now.savesOnce;
    // Refusing this try says nothing about one whose reply was lost.
    if (memory.unsure) throw new Error(`Your earlier try may have saved, so check Schedules first. This one was refused: ${older ? "this page and this node are on different versions, so reload the page" : (error as Error).message}.`);
    throw older ? new Error(OTHER_VERSION) : error;
  }
  return settled("saved");
}
