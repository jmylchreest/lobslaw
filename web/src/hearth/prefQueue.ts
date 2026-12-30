import { ApiError } from "../api";
import type { Status } from "../ui/setting-row";
import type { Prefs } from "./model";
import { timeZoneOrBrowser } from "./timezone";

export type PrefGroup = "quiet" | "timezone" | "sound";
export type PrefPatch = Partial<Omit<Prefs, "checksPaused">>;

/** Both must give up in time, or later choices never go. */
interface Server {
  read: () => Promise<Prefs>;
  write: (next: Prefs) => Promise<void>;
  accept: (prefs: Prefs) => void;
  /** Choices the server hasn't answered for yet. */
  unsaved: (patch: PrefPatch) => void;
  say: (group: PrefGroup, status: Status) => void;
}

const slowAfter = 1_000;

const refusal = (error: unknown, start = "Not saved.") => {
  if (!(error instanceof ApiError)) return `${start} Could not reach this node. Try again in a moment.`;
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
    let next: Prefs;
    try {
      next = { ...await read(), ...patch };
      next.timezone = timeZoneOrBrowser(next.timezone);
    } catch (error) {
      return { error: refusal(error) };
    }
    try {
      await write(next);
    } catch (error) {
      // A lost answer may still have been a save.
      const now = error instanceof ApiError ? undefined : await read().catch(() => undefined);
      if (!now || !holds(now, patch)) return { error: refusal(error, "This may not be saved.") };
      next = now;
    }
    accept(next);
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
