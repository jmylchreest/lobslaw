import type { Prefs } from "./model";
import { timeZoneOrBrowser } from "./timezone";
import type { Status } from "../ui/setting-row";

export type PrefGroup = "quiet" | "timezone" | "sound";
export type PrefPatch = Partial<Omit<Prefs, "checksPaused">>;

interface Server {
  read: () => Promise<Prefs>;
  write: (next: Prefs) => Promise<void>;
  /** Choices the server hasn't answered for yet. */
  unsaved: (patch: PrefPatch) => void;
  answered: (group: PrefGroup, status: Status) => void;
}

const refusal = (error: unknown) => {
  const text = (error as Error).message;
  return `Not saved. ${text.charAt(0).toUpperCase()}${text.slice(1)}`;
};

/** One write at a time; a newer choice replaces the one still waiting. */
export function prefQueue({ read, write, unsaved, answered }: Server) {
  const waiting = new Map<PrefGroup, PrefPatch>();
  let sending: PrefPatch | undefined;
  const tell = () => unsaved(Object.assign({}, sending, ...waiting.values()));

  async function drain() {
    while (waiting.size) {
      const [group, patch] = waiting.entries().next().value!;
      waiting.delete(group);
      sending = patch;
      let status: Status;
      try {
        const next = { ...await read(), ...patch };
        await write({ ...next, timezone: timeZoneOrBrowser(next.timezone) });
        status = { saved: "Saved." };
      } catch (error) {
        status = { error: refusal(error) };
      }
      sending = undefined;
      // "Saved." would be early while a newer choice waits.
      if (status.error || !waiting.has(group)) answered(group, status);
      tell();
    }
  }

  return (group: PrefGroup, patch: PrefPatch) => {
    const idle = !sending && !waiting.size;
    waiting.set(group, { ...waiting.get(group), ...patch });
    tell();
    if (idle) void drain();
  };
}
