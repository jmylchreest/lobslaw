import { useEffect, useRef, useState } from "react";
import { useDesk } from "../../frame/DeskProvider";
import { hearthApi, type Snapshot } from "../../hearth/model";
import type { Status } from "../../ui/setting-row";
import { Overtaken, savePreferences, type PrefPatch } from "./savePreferences";

export type PrefGroup = "quiet" | "timezone" | "sound";

const said = (error: unknown) => {
  const text = (error as Error).message;
  return `Not saved. ${text.charAt(0).toUpperCase()}${text.slice(1)}`;
};

/** Each change saves at once, one at a time, and goes back if refused. */
export function usePreferences() {
  const { state, mutate, reload, setMessage } = useDesk();
  const [pending, setPending] = useState<PrefPatch>({});
  const [status, setStatus] = useState<Partial<Record<PrefGroup, Status>>>({});
  const queue = useRef(Promise.resolve());
  const waiting = useRef(new Map<string, number>());
  // What the server should hold before the next write.
  const expected = useRef<PrefPatch>({});
  const here = useRef(true);
  useEffect(() => {
    here.current = true;
    return () => { here.current = false; };
  }, []);

  function save(group: PrefGroup, patch: PrefPatch, seen: PrefPatch = state.prefs) {
    const keys = Object.keys(patch) as (keyof PrefPatch)[];
    for (const key of keys) {
      if (!waiting.current.get(key)) Object.assign(expected.current, { [key]: seen[key] });
      waiting.current.set(key, (waiting.current.get(key) ?? 0) + 1);
    }
    setPending(now => ({ ...now, ...patch }));
    setStatus(now => ({ ...now, [group]: {} }));
    queue.current = queue.current.then(async () => {
      try {
        await savePreferences(patch, expected.current, async () => (await hearthApi.get<Snapshot>()).prefs, next => mutate("settings", next));
        Object.assign(expected.current, patch);
        setStatus(now => ({ ...now, [group]: { saved: "Saved." } }));
      } catch (error) {
        if (error instanceof Overtaken) await reload();
        setStatus(now => ({ ...now, [group]: { error: said(error) } }));
        // Nobody is left on the page to read it.
        if (!here.current) setMessage(said(error));
      } finally {
        for (const key of keys) {
          const left = waiting.current.get(key)! - 1;
          waiting.current.set(key, left);
          if (!left) setPending(now => ({ ...now, [key]: undefined }));
        }
      }
    });
  }

  const shown = { ...state.prefs };
  for (const [key, value] of Object.entries(pending)) if (value !== undefined) Object.assign(shown, { [key]: value });
  return { prefs: shown, saved: state.prefs, status, save };
}
