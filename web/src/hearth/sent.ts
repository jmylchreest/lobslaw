import { ApiError } from "../api";
import { id, type Job, type Snapshot } from "./model";
import { OTHER_VERSION } from "./prefQueue";

/** A refusal is an answer; anything else leaves it unknown whether the server acted. */
export const replyLost = (error: unknown) => !(error instanceof ApiError && error.status < 500);

/** The job a pending request ID started, once the snapshot shows it. */
export const startedAs = (jobs: Job[] | null | undefined, request: string | undefined) => request ? jobs?.find(job => job.request === request) : undefined;

/** Saves under one request ID, kept until the answer is known, so nothing is saved twice. "changed" means an earlier try saved other settings. */
export async function saveOnce(memory: { save?: string }, { list, send, read, press }: {
  list: "schedules" | "monitors"; send: (request: string) => Promise<unknown>; read: () => Promise<Snapshot>; press: string;
}): Promise<"saved" | "changed"> {
  const again = !!memory.save, request = memory.save ??= id();
  try {
    await send(request);
  } catch (error) {
    const now = await read().catch(() => undefined), held = now?.[list]?.some(item => item.request === request);
    if (replyLost(error)) {
      // After an earlier try, only the server can say which settings it holds.
      if (again || !held) throw new Error(`No reply, so it may have saved. Pressing ${press} again is safe.`);
    } else if (held && (error as ApiError).status === 409) {
      delete memory.save;
      return "changed";
    } else {
      // A node put back to an older version refuses the request ID itself.
      throw now && !now.savesOnce ? new Error(OTHER_VERSION) : error;
    }
  }
  delete memory.save;
  return "saved";
}
