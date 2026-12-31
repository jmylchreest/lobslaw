import { ApiError } from "../api";
import type { Job } from "./model";

/** A refusal is an answer; anything else leaves it unknown whether the server acted. */
export const replyLost = (error: unknown) => !(error instanceof ApiError && error.status < 500);

/** The job a pending request ID started, once the snapshot shows it. */
export const startedAs = (jobs: Job[] | null | undefined, request: string | undefined) => request ? jobs?.find(job => job.request === request) : undefined;

// The server never hands these back.
const UNRETURNED = ["key", "identifier", "consent"];
const plain = (value: unknown) => JSON.stringify(Array.isArray(value) && !value.length ? "" : value ?? "");

/** Whether a saved record holds everything that was sent. */
export const isRecordOf = (record: object, sent: object) =>
  Object.entries(sent).every(([name, value]) => UNRETURNED.includes(name) || plain((record as Record<string, unknown>)[name]) === plain(value));

/** Saves whose reply was lost: what was there before, and what was sent. */
export type Lost = Map<string, { before: string[]; sent: object }>;

/** "changed" means an earlier try saved other settings; nothing sent. */
export async function saveOnce({ lost, key, body, held, read, send, where }: {
  lost: Lost; key: string; body: object; held: { id: string }[]; read: () => Promise<{ id: string }[]>; send: () => Promise<unknown>; where: string;
}): Promise<"saved" | "changed" | undefined> {
  const arrived = async ({ before, sent }: { before: string[]; sent: object }) => {
    const items = await read().catch(() => { throw new Error(`No reply, so it may have saved. Check ${where} before trying again.`); });
    return items.some(item => !before.includes(item.id) && isRecordOf(item, sent));
  };
  const earlier = lost.get(key);
  if (earlier && await arrived(earlier)) {
    lost.delete(key);
    return JSON.stringify(earlier.sent) === JSON.stringify(body) ? "saved" : "changed";
  }
  const attempt = { before: earlier?.before ?? held.map(item => item.id), sent: body };
  lost.set(key, attempt);
  try {
    await send();
  } catch (error) {
    if (!replyLost(error)) {
      lost.delete(key);
      throw error;
    }
    if (!await arrived(attempt)) throw new Error(`No reply, and it isn't in ${where} yet. You can try again.`);
    lost.delete(key);
    return "saved";
  }
  lost.delete(key);
}
