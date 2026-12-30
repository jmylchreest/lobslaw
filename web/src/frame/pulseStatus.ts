import { date, type Snapshot } from "../hearth/model";

export function pulseStatus(state?: Snapshot) {
  const at = Date.parse(state?.last || "");
  if (!Number.isFinite(at) || state?.last.startsWith("0001")) return { warning: true, label: "Checking the Hearth", time: "Waiting for the first check" };
  const seconds = Math.max(0, (Date.now() - at) / 1000);
  if (seconds > 45) return { warning: true, label: "Last Hearth check", time: date(state?.last) };
  return { warning: false, label: "Hearth is awake", time: seconds < 10 ? "Checked just now" : `Checked ${Math.floor(seconds)} seconds ago` };
}
