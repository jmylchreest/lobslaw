import { useCallback, useRef, useState } from "react";
import { hearthApi, type Prefs, type Snapshot } from "../hearth/model";
import { prefQueue, type PrefGroup, type PrefPatch } from "../hearth/prefQueue";
import type { Status } from "../ui/setting-row";

/** Preference saves outlive the page that asked for them. */
export function usePrefSaving(accept: (prefs: Prefs) => void, report: (message: string) => void) {
  const [pending, setPending] = useState<PrefPatch>({});
  const [status, setStatus] = useState<Partial<Record<PrefGroup, Status>>>({});
  const watchers = useRef(0);
  const [send] = useState(() => prefQueue({
    read: async () => (await hearthApi.get<Snapshot>()).prefs,
    write: async next => {
      await hearthApi.post("settings", next);
      accept(next);
    },
    unsaved: setPending,
    answered: (group, answer) => {
      setStatus(now => ({ ...now, [group]: answer }));
      // Nobody is left on the page to read it.
      if (answer.error && !watchers.current) report(answer.error);
    },
  }));
  const save = useCallback((group: PrefGroup, patch: PrefPatch) => {
    setStatus(now => ({ ...now, [group]: {} }));
    send(group, patch);
  }, [send]);
  const watch = useCallback(() => {
    watchers.current++;
    return () => {
      watchers.current--;
      setStatus({});
    };
  }, []);
  return { pending, status, save, watch };
}
