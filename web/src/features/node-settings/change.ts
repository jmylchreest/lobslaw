import { ApiError, api, type SettingRow } from "../../api";
import { inTime } from "../../lib/inTime";

export type Outcome = { status: "idle" } | { status: "saved" | "error"; message: string; draft?: string; invalid?: boolean };
export type Intent = "save" | "reset";
export type Written = Pick<SettingRow, "key" | "value" | "source">;

export const idle: Outcome = { status: "idle" };

export const overtaken = "Someone else changed this first. The latest value is shown; check it and save again if you still want your change.";

export function shown(row: SettingRow, value: number | undefined) {
  if (value === undefined) return "Not set";
  return value === 0 && row.zero_means ? "Unlimited" : value.toLocaleString("en-GB");
}

/** Whether a blank or zero can mean no limit here. */
export const unlimited = (row: SettingRow) => !!row.zero_means && (row.value === 0 || row.min === 0);

// Server errors carry Go prefixes and config keys; people only need the rest.
export function tidy(message: string): string {
  const text = message.replace(/^settings:\s*/, "").replace(/^[a-z ]+:\s+/, "").replace(/^[a-z_]+(\.[a-z_]+)+\s+/, "")
    .replace("compute.context.compact_max_summary_tokens", "the summary budget");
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

function refused(row: SettingRow, raw: string): string | undefined {
  const next = raw === "" && row.zero_means && row.min === 0 ? 0 : raw === "" ? NaN : Number(raw);
  const { min = -Infinity, max = Infinity } = row;
  if (Number.isInteger(next) && next >= min && next <= max) return undefined;
  if (row.min === undefined || row.max === undefined) return "Enter a whole number.";
  return `Enter a whole number from ${row.min.toLocaleString("en-GB")} to ${row.max.toLocaleString("en-GB")}.`;
}

// Limits share one revision, so writes take turns, across visits too.
let last: Promise<unknown> | undefined;
function inTurn<T>(job: () => Promise<T>): Promise<T> {
  const next = Promise.resolve(last).then(job);
  const done = next.catch(() => {}).then(() => { if (last === done) last = undefined; });
  last = done;
  return next;
}
/** Resolves when no write is on its way. Undefined if none is. */
export const underway = () => last;

// Our last writes are never taken for someone else's change.
const ours = new Map<string, string>();
const stamp = (row: Written) => `${row.source} ${row.value}`;

/** Once something else has been seen, our old write proves nothing. */
export function seen(rows: SettingRow[]) {
  for (const row of rows) if (ours.get(row.key) !== stamp(row)) ours.delete(row.key);
}

const find = async (key: string) => {
  const view = await api.settings(inTime());
  return { revision: view.revision, now: view.settings.find(row => row.key === key) };
};

async function write(row: SettingRow, intent: Intent, value: number): Promise<Written> {
  const wanted: Written = intent === "reset" ? { key: row.key, value: row.file_value, source: "file" } : { key: row.key, value, source: "stored" };
  for (let tries = 1; ; tries++) {
    const { revision, now } = await find(row.key);
    if (intent === "reset" && now?.source === "file") throw new ApiError(404, "no stored override");
    if (now && stamp(now) === stamp(wanted)) return wanted;
    if (!now || (stamp(now) !== stamp(row) && stamp(now) !== ours.get(row.key))) throw new ApiError(409, "changed");
    ours.set(row.key, stamp(wanted));
    try {
      if (intent === "reset") await api.clearSetting(row.key, revision, inTime());
      else await api.setSetting(row.key, value, revision, inTime());
      return wanted;
    } catch (e) {
      if (!(e instanceof ApiError)) {
        // A lost answer may still have been a save.
        const after = await find(row.key).catch(() => undefined);
        if (after?.now && stamp(after.now) === stamp(wanted)) return wanted;
      }
      // Another limit moved the revision between the read and the write.
      if (!(e instanceof ApiError && e.status === 409) || tries === 3) throw e;
    }
  }
}

export async function applyChange(row: SettingRow, intent: Intent, text: string, accept: (written: Written) => void, reload: () => Promise<void>): Promise<Outcome> {
  const reset = intent === "reset";
  const raw = text.trim();
  const wrong = !reset && refused(row, raw);
  if (wrong) return { status: "error", message: wrong, draft: raw, invalid: true };
  try {
    accept(await inTurn(() => write(row, intent, Number(raw))));
  } catch (e) {
    if (e instanceof ApiError && (e.status === 409 || e.status === 404)) {
      await reload();
      return { status: "error", message: e.status === 409 ? overtaken : "Already using the config.toml value." };
    }
    return { status: "error", message: failure(e), draft: reset ? undefined : raw, invalid: e instanceof ApiError && e.status === 400 };
  }
  await reload();
  return { status: "saved", message: reset ? "Back to the config.toml value." : "Saved. New turns will use it." };
}
