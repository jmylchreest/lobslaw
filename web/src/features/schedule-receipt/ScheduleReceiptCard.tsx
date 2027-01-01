import { useEffect, useState } from "react";
import { api, ApiError, type ScheduleReceipt } from "../../api";
import { useAsyncAction, useLoad } from "../../components/ui";
import { Icon } from "../../ui/icon";
import { receiptCadence, receiptTime, receiptZone } from "../../lib/scheduleReceiptTime";

export function useScheduleReceipts(bot: string | undefined, owner: string, active: boolean) {
  const { data, error, reload } = useLoad(async () => ({ bot, owner, receipts: bot && owner ? await api.scheduleReceipts(bot) : [] }), [bot, owner]);
  useEffect(() => {
    if (!bot || !owner) return;
    const refresh = () => { if (!document.hidden) void reload(); };
    const completed = (event: Event) => {
      if ((event as CustomEvent<string>).detail === bot) refresh();
    };
    // Look for the receipt while the model is still composing its answer.
    const timer = window.setInterval(refresh, active ? 2_000 : 15_000);
    window.addEventListener("lobslaw:chat-completed", completed);
    return () => { clearInterval(timer); window.removeEventListener("lobslaw:chat-completed", completed); };
  }, [bot, owner, active, reload]);
  return { receipts: data?.bot === bot && data?.owner === owner ? data.receipts : [], stale: !!error, reload };
}

export function ScheduleReceiptCard({ receipt, bot, timezone, stale, reload }: {
  receipt: ScheduleReceipt; bot: string; timezone: string; stale: boolean; reload: () => Promise<void>;
}) {
  const { pending: busy, run } = useAsyncAction();
  const [error, setError] = useState("");
  const [change, setChange] = useState<{ prior: string; next: string }>();
  useEffect(() => { if (change && change.prior !== receipt.status) setChange(undefined); }, [receipt.status, change]);
  const once = receipt.kind === "once";
  const status = change?.prior === receipt.status ? change.next : receipt.status;
  const action = status === "pending" && once ? "Cancel" : status === "scheduled" && !once ? "Pause" : undefined;
  const cadence = once ? undefined : receiptCadence(receipt.schedule);
  const zone = receiptZone(cadence?.timezone || timezone);
  const time = once ? receipt.due_at : status === "scheduled" ? receipt.next_run : undefined;
  const label = ({ cancelled: "Cancelled", paused: "Paused", done: "Done", failed: "Failed", dispatched: "Dispatched", dispatching: "Starting", needs_approval: "Didn't run: needed your approval" } as Record<string, string>)[receipt.outcome || status];
  function act() {
    if (action) run(saveChange);
  }

  async function saveChange() {
    setError("");
    try {
      if (once) await api.cancelChatReminder(bot, receipt.id);
      else await api.setRoutineEnabled(bot, receipt.id, false);
      setChange({ prior: receipt.status, next: once ? "cancelled" : "paused" });
    } catch (e) {
      setError(once && e instanceof ApiError && e.status === 409 ? "This reminder changed or has already started." : "Couldn’t save the change. Try again.");
    } finally {
      void reload();
    }
  }

  return <article className="hb-schedule-receipt" aria-label={once ? "One-time reminder receipt" : "Recurring routine receipt"}>
    <Icon name="clock" size={20} />
    <div className="hb-schedule-receipt-main">
      <strong>{receipt.title}</strong>
      <div className="hb-schedule-receipt-meta">
        <span className="hb-eyebrow">{once ? "Once" : "Recurring"}</span>
        {cadence && <> · <span>{cadence.label}{cadence.timezone ? ` (${cadence.timezone})` : ""}</span></>}
        {time && <> · <time dateTime={time} title={zone}>{once ? "" : "Next: "}{receiptTime(time, zone)}</time></>}
        {label && <> · <span role="status">{label}</span></>}
      </div>
      {stale && <small>Couldn’t refresh the schedule.</small>}
      {error && <small role="alert">{error}</small>}
    </div>
    {action && <button type="button" className="hb-btn" disabled={busy} aria-busy={busy} aria-label={`${action}: ${receipt.title}`} onClick={act}>{busy ? "Saving…" : action}</button>}
  </article>;
}
