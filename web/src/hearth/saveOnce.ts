import { ApiError } from "../api";

/** A refusal is an answer; anything else leaves it unknown whether the server acted. */
export const replyLost = (error: unknown) => !(error instanceof ApiError && error.status < 500);

/** Looks before resending; returns what an earlier try had saved. */
export async function saveOnce<T extends { id: string }>({ lost, key, held, read, same, send, where }: {
  lost: Map<string, string[]>; key: string; held: T[]; read: () => Promise<T[]>; same: (item: T) => boolean; send: () => Promise<unknown>; where: string;
}): Promise<T | undefined> {
  // Only a record that wasn't there before the first try can be ours.
  const look = async (before: string[]) => {
    const items = await read().catch(() => { throw new Error(`No reply, so it may have saved. Check ${where} before trying again.`); });
    const found = items.find(item => !before.includes(item.id) && same(item));
    if (found) lost.delete(key);
    return found;
  };
  const earlier = lost.get(key);
  const saved = earlier && await look(earlier);
  if (saved) return saved;
  const before = earlier ?? held.map(item => item.id);
  lost.set(key, before);
  try {
    await send();
  } catch (error) {
    if (!replyLost(error)) {
      lost.delete(key);
      throw error;
    }
    const found = await look(before);
    if (found) return found;
    throw new Error(`No reply, and it isn't in ${where} yet. You can try again.`);
  }
  lost.delete(key);
}
