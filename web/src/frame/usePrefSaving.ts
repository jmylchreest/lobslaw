import { useCallback, useEffect, useRef, useState } from "react";
import { hearthApi, type Prefs, type Snapshot } from "../hearth/model";
import { prefQueue, type PrefGroup, type PrefPatch } from "../hearth/prefQueue";
import { inTime } from "../lib/inTime";
import type { Status } from "../ui/setting-row";

/** Preference saves outlive the page that asked for them. */
export function usePrefSaving(accept: (prefs: Prefs) => void, report: (message: string) => void) {
  const [pending, setPending] = useState<PrefPatch>({});
  const [status, setStatus] = useState<Partial<Record<PrefGroup, Status>>>({});
  const watchers = useRef(0);
  const [queue] = useState(() => prefQueue({
    read: async () => (await hearthApi.get<Snapshot>("", inTime())).prefs,
    write: next => hearthApi.post("settings", next, inTime()),
    accept,
    unsaved: setPending,
    say: (group, answer) => {
      setStatus(now => ({ ...now, [group]: answer }));
      // Nobody is left on the page to read it.
      if (answer.error && !watchers.current) report(answer.error);
    },
  }));
  const save = useCallback((group: PrefGroup, patch: PrefPatch) => {
    setStatus(now => ({ ...now, [group]: {} }));
    queue.save(group, patch);
  }, [queue]);
  const watch = useCallback(() => {
    watchers.current++;
    return () => {
      watchers.current--;
      setStatus({});
    };
  }, []);
  const unsent = Object.keys(pending).length > 0;
  useEffect(() => {
    if (!unsent) return;
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [unsent]);
  return { pending, status, save, watch, settled: queue.settled };
}
