import { useEffect, useState } from "react";
import { request } from "../api";
import { pollSerially } from "../components/ui";
import type { RoutineHistory } from "./model";

const POLL_MS = 30_000;

/** Schedules' run history, bot routines included; read slowly, one at a time. */
export function useRoutineHistories() {
  const [histories, setHistories] = useState<RoutineHistory[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    const stop = pollSerially(async () => {
      try {
        setHistories(await request<RoutineHistory[]>("/v1/hearth/routine-history", { signal: controller.signal }));
        setLoaded(true);
        setFailed(false);
      } catch {
        if (!controller.signal.aborted) {
          setHistories([]);
          setFailed(true);
        }
      }
    }, POLL_MS);
    return () => {
      stop();
      controller.abort();
    };
  }, []);
  return { histories, loaded, failed };
}
