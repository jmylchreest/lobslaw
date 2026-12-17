import { useActionState, useCallback, useEffect, useOptimistic, useRef, useState, type MouseEvent } from "react";
import { Link } from "react-router-dom";
import { ApiError, api, type SettingRow, type SettingsView } from "../api";
import "./styles/system-settings.css";

const copy: Record<string, { label: string; about: string }> = {
  "compute.limits.max_tool_calls_per_turn": { label: "Tool calls per turn", about: "The most tool calls one turn may make before it stops and replies." },
  "compute.context.tail_tokens": { label: "Recent conversation replayed", about: "How much of the latest conversation each turn sees word for word. It must stay above the summary budget." },
  "compute.max_recall": { label: "Memories offered per turn", about: "How many remembered items are added to a turn without being asked for." },
  "compute.max_recall_tokens": { label: "Memory space per turn", about: "The most of the context window those remembered items may take." },
};

export type Outcome = { status: "idle" } | { status: "saved" | "error"; message: string; draft?: string };

const idle: Outcome = { status: "idle" };

const when = new Intl.DateTimeFormat("en-GB", { day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit" });

export function shown(row: SettingRow, value: number | undefined) {
  if (value === undefined) return "Not set";
  return value === 0 && row.zero_means ? "Unlimited" : value.toLocaleString("en-GB");
}

// Server errors carry Go prefixes such as "settings: value out of bounds: "; people only need the rest.
export function tidy(message: string): string {
  const text = message.replace(/^settings:\s*/, "").replace(/^[a-z ]+:\s+/, "");
  return text.charAt(0).toUpperCase() + text.slice(1);
}

function failure(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.status === 403) return "Your account is not allowed to change settings.";
    if (error.status === 503) return "The cluster is not ready. Try again in a moment.";
    return tidy(error.message);
  }
  return "Could not reach this node. Try again in a moment.";
}

export function SystemSettings() {
  const [view, setView] = useState<SettingsView>();
  const [error, setError] = useState("");
  const load = useCallback(async () => {
    try {
      setView(await api.settings());
      setError("");
    } catch (e) {
      setError(failure(e));
    }
  }, []);
  useEffect(() => { void load(); }, [load]);

  const live = view?.settings.filter((r) => r.tier === 1) ?? [];
  const file = view?.settings.filter((r) => r.tier !== 1) ?? [];
  return (
    <div className="hb-page hb-system-settings">
      <h1>System settings</h1>
      <p>Limits that shape how each turn runs, and the settings that still live in <code>config.toml</code>.</p>
      <Link className="hb-text-btn hb-sys-back" to="/settings/delivery">Back to delivery settings</Link>
      {error && <div className="hb-notice" role="alert">{error} <button type="button" className="hb-btn sm hb-sys-retry" onClick={() => void load()}>Retry</button></div>}
      {!view && !error && <p className="hb-loading">Loading settings…</p>}
      {view && <>
        <section aria-labelledby="sys-live" className="hb-sys-group">
          <h2 id="sys-live">Live</h2>
          <p>Changes reach turns that start after you save, on every node, with no restart. A saved value overrides <code>config.toml</code> across the cluster.</p>
          {!view.can_write && <p className="hb-sys-readonly">You can see these settings but not change them. Only an operator can.</p>}
          <div className="hb-sys-rows">
            {live.map((row) => <LiveRow key={row.key} row={row} revision={view.revision} onChanged={load} />)}
          </div>
        </section>
        <section aria-labelledby="sys-file" className="hb-sys-group">
          <h2 id="sys-file">Restart needed (config.toml)</h2>
          <p>These are changed in <code>config.toml</code>, and the node must restart to pick them up.{view.can_write ? " Copy the line to paste into the file." : ""}</p>
          <ul className="hb-sys-file">
            {file.map((row) => <FileRow key={row.key} row={row} writer={view.can_write} />)}
          </ul>
        </section>
      </>}
    </div>
  );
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
      return { status: "error", message: e.status === 409 ? "Someone else changed this first. The latest value is shown; check it and save again if you still want your change." : "Already using the config.toml value." };
    }
    return { status: "error", message: failure(e), draft: reset ? undefined : raw };
  }
}

export function LiveRow({ row, revision, onChanged }: { row: SettingRow; revision: number; onChanged: () => Promise<void> }) {
  const info = copy[row.key] ?? { label: row.key, about: "" };
  const current = typeof row.value === "number" ? row.value : undefined;
  const [now, setNow] = useOptimistic(current);
  const stored = row.source === "stored";
  const [outcome, act, pending] = useActionState((_: Outcome, form: FormData) => applyChange(row, revision, form, setNow, onChanged), idle);
  const input = useRef<HTMLInputElement>(null);
  // A button that unmounts or a disabled one drops focus to the page; bring it back to the field once the action settles.
  useEffect(() => {
    if (outcome.status !== "idle" && document.activeElement === document.body) input.current?.focus();
  }, [outcome]);
  const holdWhilePending = (event: MouseEvent) => { if (pending) event.preventDefault(); };

  const id = row.key.replaceAll(".", "-");
  const bounds = row.min !== undefined && row.max !== undefined ? `Allowed ${row.min.toLocaleString("en-GB")} to ${row.max.toLocaleString("en-GB")}.` : "";
  const fileValue = row.file_value !== undefined ? shown(row, row.file_value) : "";
  const draft = outcome.status === "error" ? outcome.draft : undefined;
  const start = draft ?? (current === 0 ? "" : String(current ?? ""));
  return (
    <form className="hb-sys-row" action={act} aria-labelledby={`${id}-label`} aria-busy={pending}>
      <div className="hb-sys-head">
        <h3 id={`${id}-label`}>{info.label}</h3>
        <span className="hb-sys-badge" data-source={row.source}>{stored ? "Changed in Hob" : "From config.toml"}</span>
      </div>
      {info.about && <p id={`${id}-about`}>{info.about}</p>}
      <p className="hb-sys-now">Now <strong>{shown(row, now)}</strong>{row.zero_means && now === 0 && " (no cap)"}</p>
      <p className="hb-sys-meta">
        {[bounds, fileValue && `config.toml has ${fileValue}.`, stored && row.updated_by && `Changed by ${row.updated_by}${row.updated_at ? ` on ${when.format(new Date(row.updated_at))}` : ""}.`].filter(Boolean).join(" ")}
      </p>
      {row.can_write && <div className="hb-sys-edit">
        <label className="sr-only" htmlFor={`${id}-input`}>{info.label}</label>
        <input ref={input} id={`${id}-input`} name="value" type="number" inputMode="numeric" step={1} min={row.min} max={row.max} required
          defaultValue={start} placeholder={row.zero_means ? "Unlimited" : undefined} aria-describedby={`${id}-about ${id}-status`} />
        <button type="submit" name="intent" value="save" className="hb-btn primary" aria-disabled={pending} onClick={holdWhilePending}>{pending ? "Saving…" : "Save"}</button>
        {stored && <button type="submit" name="intent" value="reset" formNoValidate className="hb-btn" aria-disabled={pending} onClick={holdWhilePending}>Use file value</button>}
      </div>}
      <p id={`${id}-status`} className="hb-sys-status" data-status={outcome.status} role={outcome.status === "error" ? "alert" : "status"}>
        {outcome.status === "idle" ? "" : outcome.message}
      </p>
    </form>
  );
}

export function FileRow({ row, writer }: { row: SettingRow; writer: boolean }) {
  const state = row.secret ? "Hidden" : row.set ? "Set" : "Not set";
  return (
    <li className="hb-sys-file-row">
      <div>
        <code className="hb-sys-key">{row.key}</code>
        <span className="hb-sys-kind">{row.kind}</span>
        <span className="hb-sys-state" data-state={state}>{state}</span>
      </div>
      {writer && row.toml && <div className="hb-sys-toml">
        <code>{row.toml}</code>
        <CopyButton text={row.toml} label={row.key} />
      </div>}
    </li>
  );
}

function CopyButton({ text, label }: { text: string; label: string }) {
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle");
  const timer = useRef<number>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  async function copyLine() {
    try {
      await navigator.clipboard.writeText(text);
      setState("copied");
    } catch {
      setState("failed");
    }
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setState("idle"), 2000);
  }
  const said = state === "copied" ? "Copied" : state === "failed" ? "Copy failed" : "";
  return <>
    <button type="button" className="hb-btn sm" aria-label={`Copy TOML for ${label}`} onClick={() => void copyLine()}>{said || "Copy"}</button>
    <span className="sr-only" role="status">{said && `${said}: ${label}`}</span>
  </>;
}
