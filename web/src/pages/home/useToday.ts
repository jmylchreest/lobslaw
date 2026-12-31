import { useEffect, useState } from "react";
import { useLoad } from "../../components/ui";
import { useDesk } from "../../frame/DeskProvider";
import { hearthApi, type DailyAgenda } from "../../hearth/model";
import { clock } from "../../hearth/presentation";
import { FALLBACK_TIMEZONE } from "../../hearth/timezone";
import { agendaDay } from "../../lib/today";

const TICK = 15_000;

/** The time, today's calendar, and Catch me up. */
export function useToday() {
  const { state, check: readAgain } = useDesk();
  const zone = state.prefs.timezone || FALLBACK_TIMEZONE;
  // Keeps the day, the hour and "later" moving between polls.
  const [, setTicks] = useState(0);
  const now = Date.now();
  useEffect(() => {
    const tick = () => setTicks(count => count + 1);
    const timer = setInterval(tick, TICK);
    document.addEventListener("visibilitychange", tick);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", tick);
    };
  }, []);

  const [refresh, setRefresh] = useState(0);
  const day = agendaDay(now, zone);
  const calendar = useLoad(
    async () => ({ day, zone, agenda: await hearthApi.get<DailyAgenda>(`daily-agenda?timezone=${encodeURIComponent(zone)}`) }),
    [zone, day, refresh],
  );
  const agenda = calendar.data?.day === day && calendar.data.zone === zone ? calendar.data.agenda : undefined;

  return {
    now, zone,
    calendar: { agenda, loading: calendar.loading, failed: !!calendar.error, retry: () => void calendar.reload() },
    check: async () => {
      setRefresh(value => value + 1);
      await readAgain();
    },
  };
}

/** When everything was last read, or that it couldn't be. */
export function useChecked(current: boolean, checking: boolean, check: () => Promise<void>) {
  const [busy, setBusy] = useState(false);
  const [at, setAt] = useState<number>();
  useEffect(() => { if (current) setAt(before => before ?? Date.now()); }, [current]);
  return {
    said: busy || (checking && !current) ? "Checking the workshop…" : !current ? "Couldn’t check everything" : `Checked at ${clock(at ?? Date.now())}`,
    check: () => {
      setBusy(true);
      void check().finally(() => {
        setAt(Date.now());
        setBusy(false);
      });
    },
  };
}
