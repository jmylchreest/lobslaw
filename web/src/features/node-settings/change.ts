import { ApiError, api, type SettingRow } from "../../api";

export type Outcome = { status: "idle" } | { status: "saved" | "error"; message: string; draft?: string };

export const idle: Outcome = { status: "idle" };

export const overtaken = "Someone else changed this first. The latest value is shown; check it and save again if you still want your change.";

export function shown(row: SettingRow, value: number | undefined) {
  if (value === undefined) return "Not set";
  return value === 0 && row.zero_means ? "Unlimited" : value.toLocaleString("en-GB");
}

// Server errors carry Go prefixes such as "settings: value out of bounds: "; people only need the rest.
export function tidy(message: string): string {
  const text = message.replace(/^settings:\s*/, "").replace(/^[a-z ]+:\s+/, "");
  return text.charAt(0).toUpperCase() + text.slice(1);
}

export function failure(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.status === 403) return "Your account is not allowed to change settings.";
    if (error.status === 503) return "The cluster is not ready. Try again in a moment.";
    return tidy(error.message);
  }
  return "Could not reach this node. Try again in a moment.";
}

export async function applyChange(row: SettingRow, revision: number, form: FormData, setNow: (value: number | undefined) => void, reload: () => Promise<void>): Promise<Outcome> {
  const reset = form.get("intent") === "reset";
  const raw = String(form.get("value") ?? "").trim();
  const next = Number(raw);
  if (!reset && (raw === "" || !Number.isInteger(next))) return { status: "error", message: "Enter a whole number.", draft: raw };
  setNow(reset ? row.file_value : next);
  try {
    if (reset) await api.clearSetting(row.key, revision);
    else await api.setSetting(row.key, next, revision);
    await reload();
    return { status: "saved", message: reset ? "Back to the config.toml value." : "Saved. New turns will use it." };
  } catch (e) {
    if (e instanceof ApiError && (e.status === 409 || e.status === 404)) {
      await reload();
      return { status: "error", message: e.status === 409 ? overtaken : "Already using the config.toml value." };
    }
    return { status: "error", message: failure(e), draft: reset ? undefined : raw };
  }
}
