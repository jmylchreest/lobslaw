import { useEffect, useState } from "react";
import { request } from "../api";
import { pollSerially } from "../components/ui";
import { inTime } from "./inTime";
import type { RoutineHistory } from "./model";

const POLL_MS = 30_000;

/** Schedules' run history, bot routines included; read slowly, one at a time. */
export function useRoutineHistories() {
  const [histories, setHistories] = useState<RoutineHistory[]>([]);
  const [history, setHistory] = useState<"loading" | "read" | "failed">("loading");
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    const stop = pollSerially(async () => {
      try {
        setHistories(await request<RoutineHistory[]>("/v1/hearth/routine-history", { signal: AbortSignal.any([controller.signal, inTime()]) }));
        setHistory("read");
      } catch {
        if (!controller.signal.aborted) {
          setHistories([]);
          setHistory("failed");
        }
      }
    }, POLL_MS);
    return () => {
      stop();
      controller.abort();
    };
  }, [revision]);
  return { histories, history, refresh: () => setRevision(value => value + 1) };
}
