import { ApiError } from "../api";
import type { Status } from "../ui/setting-row";
import type { Prefs } from "./model";

export type PrefGroup = "quiet" | "timezone" | "sound";
export type PrefPatch = Partial<Omit<Prefs, "checksPaused">>;

/** Both must give up in time, or later choices never go. */
interface Server {
  read: () => Promise<Prefs>;
  /** Changes only what it is given; the server keeps the rest. */
  write: (patch: PrefPatch) => Promise<unknown>;
  accept: (patch: PrefPatch) => void;
  /** Choices the server hasn't answered for yet. */
  unsaved: (patch: PrefPatch) => void;
  say: (group: PrefGroup, status: Status) => void;
}

const slowAfter = 1_000;

export const OTHER_VERSION = "Not saved. This page and this node are on different versions. Reload the page and try again.";

const refusal = (error: unknown) => {
  if (!(error instanceof ApiError)) return "This may not be saved. Could not reach this node. Try again in a moment.";
  // A node put back to an older version has no such address.
  if (error.status === 404) return OTHER_VERSION;
  return `Not saved. ${error.message.charAt(0).toUpperCase()}${error.message.slice(1)}`;
};

const holds = (prefs: Prefs, patch: PrefPatch) =>
  Object.entries(patch).every(([key, value]) => prefs[key as keyof PrefPatch] === value);

/** One write at a time; a newer choice replaces the one still waiting. */
export function prefQueue({ read, write, accept, unsaved, say }: Server) {
  const waiting = new Map<PrefGroup, PrefPatch>();
  const slow = new Map<PrefGroup, ReturnType<typeof setTimeout>>();
  let sending: PrefPatch | undefined;
  let draining = Promise.resolve();
  const tell = () => unsaved(Object.assign({}, sending, ...waiting.values()));

  async function send(patch: PrefPatch): Promise<Status> {
    try {
      await write(patch);
    } catch (error) {
      // A lost answer may still have been a save.
      const now = error instanceof ApiError ? undefined : await read().catch(() => undefined);
      if (!now || !holds(now, patch)) return { error: refusal(error) };
    }
    accept(patch);
    return { saved: "Saved." };
  }

  async function drain() {
    while (waiting.size) {
      const [group, patch] = waiting.entries().next().value!;
      waiting.delete(group);
      sending = patch;
      const status = await send(patch);
      sending = undefined;
      const newer = waiting.has(group);
      if (!newer) clearTimeout(slow.get(group));
      // "Saved." would be early while a newer choice waits.
      if (status.error || !newer) say(group, status);
      tell();
    }
  }

  return {
    save(group: PrefGroup, patch: PrefPatch) {
      const idle = !sending && !waiting.size;
      waiting.set(group, { ...waiting.get(group), ...patch });
      clearTimeout(slow.get(group));
      slow.set(group, setTimeout(() => say(group, { saving: true }), slowAfter));
      tell();
      if (idle) draining = drain();
    },
    /** Once nothing is left to send. */
    settled: () => draining,
  };
}
