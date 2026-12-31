import { ApiError } from "../api";
import { id, type Job } from "./model";

/** A refusal is an answer; anything else leaves it unknown whether the server acted. */
export const replyLost = (error: unknown) => !(error instanceof ApiError && error.status < 500);

/** The job a pending request ID started, once the snapshot shows it. */
export const startedAs = (jobs: Job[] | null | undefined, request: string | undefined) => request ? jobs?.find(job => job.request === request) : undefined;

/** Saves under one request ID, kept until the answer is known, so nothing is saved twice. "changed" means an earlier try saved other settings. */
export async function saveOnce(memory: { save?: string }, { send, read, press }: {
  send: (request: string) => Promise<unknown>; read: () => Promise<{ request?: string }[]>; press: string;
}): Promise<"saved" | "changed"> {
  const again = !!memory.save, request = memory.save ??= id();
  const held = () => read().then(items => items.some(item => item.request === request), () => false);
  try {
    await send(request);
  } catch (error) {
    if (replyLost(error)) {
      // After an earlier try, only the server can say which settings it holds.
      if (again || !await held()) throw new Error(`No reply, so it may have saved. Pressing ${press} again is safe.`);
    } else if ((error as ApiError).status === 409 && await held()) {
      delete memory.save;
      return "changed";
    } else throw error;
  }
  delete memory.save;
  return "saved";
}
