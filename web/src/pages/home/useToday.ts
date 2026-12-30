import { useEffect, useState } from "react";
import type { TaskApproval, InboxItem } from "../../api";
import { useLoad } from "../../components/ui";
import { useDesk } from "../../frame/DeskProvider";
import { loadCatchUp, mergeBriefing, type BriefingData, type BriefingSource } from "../../hearth/catchUp";
import { hearthApi, type DailyAgenda } from "../../hearth/model";
import { clock } from "../../hearth/presentation";
import { FALLBACK_TIMEZONE } from "../../hearth/timezone";
import { agendaDay } from "../../lib/today";

const TICK = 15_000;
const sources: Record<BriefingSource, string> = { workspace: "jobs and deliveries", approvals: "task approvals", activity: "recent hob activity" };

/** The workshop checked in full, and today's calendar. */
export function useToday() {
  const { state, taskRecords, work } = useDesk();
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
  const [checked, setChecked] = useState<{ refresh: number; data: BriefingData }>();
  const checking = checked?.refresh !== refresh;
  useEffect(() => {
    const controller = new AbortController();
    void loadCatchUp(controller.signal).then(data => {
      if (!controller.signal.aborted) setChecked({ refresh, data });
    });
    return () => controller.abort();
  }, [refresh]);

  const day = agendaDay(now, zone);
  const calendar = useLoad(
    async () => ({ day, zone, agenda: await hearthApi.get<DailyAgenda>(`daily-agenda?timezone=${encodeURIComponent(zone)}`) }),
    [zone, day, refresh],
  );
  const agenda = calendar.data?.day === day && calendar.data.zone === zone ? calendar.data.agenda : undefined;

  const merged = mergeBriefing({ workspace: state, approvals: taskRecords as TaskApproval[], activity: work as InboxItem[], issues: {}, checkedAt: now }, checked?.data);
  const issues = Object.keys(checked?.data.issues ?? {}) as BriefingSource[];
  return {
    now, zone,
    approvals: merged.approvals,
    activity: merged.activity,
    firstCheck: !checked,
    said: checking ? "Checking the workshop…" : `Checked at ${clock(checked.data.checkedAt)}`,
    note: issues.length ? `Some records did not load: ${issues.map(source => sources[source]).join(", ")}.` : undefined,
    check: () => setRefresh(value => value + 1),
    calendar: { agenda, loading: calendar.loading, failed: !!calendar.error, retry: () => void calendar.reload() },
  };
}
