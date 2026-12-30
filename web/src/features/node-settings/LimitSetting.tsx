import { useEffect, useOptimistic, useRef, useState, type FormEvent } from "react";
import type { SettingRow } from "../../api";
import { useAsyncAction } from "../../components/ui";
import { moveFocus } from "../../lib/focus";
import { Button } from "../../ui/button";
import { SaveStatus } from "../../ui/setting-row";
import { Slider } from "../../ui/slider";
import { applyChange, idle, overtaken, shown, type Outcome } from "./change";
import "./node-settings.css";

const copy: Record<string, { label: string; about: string }> = {
  "compute.limits.max_tool_calls_per_turn": { label: "Tool calls in one turn", about: "The most a turn may make before it stops and replies." },
  "compute.context.tail_tokens": { label: "Recent chat to reread, in tokens", about: "How much of the latest conversation each turn sees word for word. It must stay above the summary budget." },
  "compute.max_recall": { label: "Memories offered each turn", about: "How many remembered items are added to a turn without being asked for." },
  "compute.max_recall_tokens": { label: "Memory space each turn, in tokens", about: "The most of the context window those remembered items may take." },
};

const when = new Intl.DateTimeFormat("en-GB", { day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit" });

/** One limit the whole cluster shares. Saved only when asked. */
export function LimitSetting({ row, revision, onChanged }: { row: SettingRow; revision: number; onChanged: () => Promise<void> }) {
  const info = copy[row.key] ?? { label: row.key, about: "" };
  const current = typeof row.value === "number" ? row.value : undefined;
  const [now, setNow] = useOptimistic(current);
  // Remembers what was there when the typing started.
  const [draft, setDraft] = useState<{ text: string; base?: number }>();
  const [outcome, setOutcome] = useState<Outcome>(idle);
  const { pending, run } = useAsyncAction();
  const input = useRef<HTMLInputElement>(null);
  const stored = row.source === "stored";
  const saved = current === 0 && row.zero_means ? "" : String(current ?? "");
  const text = draft?.text ?? saved;
  const changed = draft !== undefined && draft.text !== saved;
  const value = text === "" ? undefined : Number(text);

  // A button that goes drops focus to the page.
  useEffect(() => { if (outcome.status !== "idle") moveFocus(null, input.current); }, [outcome, changed, stored, pending]);

  function edit(next: string) {
    setDraft({ text: next, base: draft ? draft.base : current });
    setOutcome(idle);
  }

  function send(intent: "save" | "reset") {
    if (pending) return;
    if (intent === "save" && draft && draft.base !== current) {
      setDraft(undefined);
      setOutcome({ status: "error", message: overtaken });
      return;
    }
    const form = new FormData();
    form.set("intent", intent);
    form.set("value", text);
    setOutcome(idle);
    run(async () => {
      const result = await applyChange(row, revision, form, setNow, onChanged);
      setOutcome(result);
      setDraft(result.status === "error" && result.draft !== undefined ? { text: result.draft, base: current } : undefined);
    });
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    if (changed) send("save");
  }

  const id = row.key.replaceAll(".", "-");
  const note = [
    row.min !== undefined && row.max !== undefined && `Allowed ${row.min.toLocaleString("en-GB")} to ${row.max.toLocaleString("en-GB")}.`,
    row.file_value !== undefined && `config.toml has ${shown(row, row.file_value)}.`,
    !stored ? "From config.toml." : row.updated_by ? `Changed by ${row.updated_by}${row.updated_at ? ` on ${when.format(new Date(row.updated_at))}` : ""}.` : "Changed in Hob.",
  ].filter(Boolean).join(" ");

  return <form className="hb-limit" noValidate onSubmit={submit} aria-labelledby={`${id}-label`} aria-busy={pending}>
    <div className="hb-limit-head">
      <h3 id={`${id}-label`}>{info.label}</h3>
      {row.can_write
        ? <input ref={input} name="value" type="number" inputMode="numeric" step={1} min={row.min} max={row.max} aria-labelledby={`${id}-label`} aria-describedby={`${id}-about ${id}-note`}
          value={text} placeholder={row.zero_means ? "Unlimited" : undefined} readOnly={pending} onChange={e => edit(e.target.value)} />
        : <strong>{shown(row, now)}</strong>}
    </div>
    {row.can_write && row.min !== undefined && row.max !== undefined && <Slider label={`${info.label}, slider`} min={row.min} max={row.max} value={value}
      valueText={value === undefined ? (row.zero_means ? "Unlimited" : "Not set") : value.toLocaleString("en-GB")} onChange={next => { if (!pending) edit(String(next)); }} />}
    {info.about && <p id={`${id}-about`}>{info.about}</p>}
    <p id={`${id}-note`}>{row.zero_means && now === 0 ? "No cap now. " : ""}{note}</p>
    {row.can_write && (changed || pending || stored) && <div className="hb-limit-actions">
      {(changed || pending) && <>
        <Button submit tone="primary" busy={pending}>{pending ? "Saving…" : "Save"}</Button>
        <Button busy={pending} onClick={() => { setDraft(undefined); setOutcome(idle); input.current?.focus(); }}>Undo</Button>
      </>}
      {stored && <Button busy={pending} onClick={() => send("reset")}>Use file value</Button>}
    </div>}
    <SaveStatus status={outcome.status === "idle" ? {} : outcome.status === "saved" ? { saved: outcome.message } : { error: outcome.message }} />
  </form>;
}
