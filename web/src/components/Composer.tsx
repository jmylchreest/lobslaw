import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { FilePreview, useUploads } from "./Uploads";
import { toComposer } from "../features/chat-panel";
import type { ContextUsage } from "../api";
import { formatFileSize, type MessageFile } from "../uploads";

/** After a draft is dropped in for you, Enter alone won't send it for this long, unless you type or press another key first. */
export const SEEDED_SEND_GUARD_MS = 500;
// Pressing one of these alone is not a decision about the draft, so it leaves the hold in place.
const modifierKeys = new Set(["Shift", "Control", "Alt", "Meta", "CapsLock"]);

export function Composer({ conversation, draft, seededAt, onChange, onSend, busy, onStop, disabled, context, contextUsage, placeholder = "Message your assistant…", label = "Message", busyHint, docked }: {
  conversation: string; draft: string; onChange: (value: string) => void; onSend: (ids: string[], files: MessageFile[]) => void;
  busy: boolean; onStop?: () => void; disabled?: boolean; context?: ReactNode; placeholder?: string; label?: string;
  contextUsage?: ContextUsage;
  /** Said while the conversation is busy with a turn this composer didn't send; Send keeps its label, disabled. */
  busyHint?: string;
  /** When the draft was seeded for the reader (Date.now()); an Enter straight after belongs to the gesture that seeded it. */
  seededAt?: number;
  /** Opt-in: a docked box with a toolbar under the field, holding these tools, the keyboard hint and Send. */
  docked?: ReactNode;
}) {
  const handled = useRef<number>(undefined);
  const focusedAt = useRef(0);
  // The hold runs from the later of seeding and focus: with a held key, focus only arrives on its release.
  const enterHeld = () => seededAt !== undefined && handled.current !== seededAt && Date.now() - Math.max(seededAt, focusedAt.current) < SEEDED_SEND_GUARD_MS;
  const id = useId();
  const input = useRef<HTMLTextAreaElement>(null);
  const form = useRef<HTMLFormElement>(null);
  const picker = useRef<HTMLInputElement>(null);
  const [dragging, setDragging] = useState(false);
  const [, updateExpiry] = useState(0);
  const { policy, error, selected, addFiles, removeFile, retryFile } = useUploads(conversation);
  const expired = selected.some((file) => file.uploaded && Date.parse(file.uploaded.expires_at) <= Date.now());
  const ready = selected.every((file) => file.state === "ready") && !expired;
  const canSend = !busy && !disabled && ready && (!!draft.trim() || !!selected.length);
  useEffect(() => {
    const expires = selected.flatMap((file) => file.uploaded ? [Date.parse(file.uploaded.expires_at)] : []);
    if (!expires.length || Math.min(...expires) <= Date.now()) return;
    const timer = window.setTimeout(() => updateExpiry((value) => value + 1), Math.min(...expires) - Date.now() + 10);
    return () => clearTimeout(timer);
  }, [selected]);
  const submit = () => {
    if (!canSend || selected.some((file) => file.uploaded && Date.parse(file.uploaded.expires_at) <= Date.now())) return;
    const ids = selected.map((file) => file.uploaded!.upload_id);
    const files = selected.map((file) => ({ name: file.uploaded!.filename || file.file.name, size: file.file.size, mime: file.mime, file: file.file }));
    onSend(ids, files);
  };
  useLayoutEffect(() => {
    if (!form.current) return;
    const element = form.current.closest(".composer-reveal") ?? form.current;
    const update = () => document.documentElement.style.setProperty("--composer-height", `${Math.ceil(element.getBoundingClientRect().height)}px`);
    const observer = new ResizeObserver(update);
    observer.observe(element); update();
    return () => { observer.disconnect(); document.documentElement.style.removeProperty("--composer-height"); };
  }, []);
  useLayoutEffect(() => {
    if (!input.current) return;
    input.current.style.height = "auto";
    input.current.style.height = `${Math.min(136, Math.max(44, input.current.scrollHeight))}px`;
  }, [draft]);
  const field = (
    <div className="composer-field grow">
      <label className="sr-only" htmlFor={id}>{label}</label>
      <textarea id={id} ref={input} className="ta" rows={1} value={draft} placeholder={placeholder} disabled={disabled} aria-describedby={[context && `${id}-context`, docked && `${id}-hint`].filter(Boolean).join(" ") || undefined}
        enterKeyHint="enter" onFocus={() => { focusedAt.current = Date.now(); }} onChange={(event) => { handled.current = seededAt; onChange(event.target.value); }} onKeyDown={(event) => {
          if (event.key !== "Enter" && !modifierKeys.has(event.key)) handled.current = seededAt;
          if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent.isComposing && !window.matchMedia("(pointer: coarse)").matches) {
            event.preventDefault(); if (!event.repeat && !enterHeld()) submit();
          }
        }} onPaste={(event) => {
          const files = Array.from(event.clipboardData.files);
          if (files.length && policy?.enabled && !busy && !disabled) { event.preventDefault(); addFiles(files); }
        }} />
    </div>
  );
  const attach = <>
    <input ref={picker} type="file" multiple className="sr-only" tabIndex={-1} aria-label="Choose attachments" accept={policy?.enabled ? [...(policy.media_types ?? []), ".txt", ".md", ".csv", ".json", ".pdf", ".xml", ".yaml", ".yml"].join(",") : undefined}
      onChange={(event) => { addFiles(Array.from(event.currentTarget.files ?? [])); event.currentTarget.value = ""; }} />
    <button className="btn ghost attach-button" type="button" aria-label="Attach files" disabled={!policy?.enabled || busy || disabled} title={policy?.enabled ? `Attach images, audio or documents (up to ${formatFileSize(policy.max_bytes)} each)` : "Uploads are unavailable on this gateway"} onClick={() => picker.current?.click()}>
      <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m9 17 8-8a3 3 0 0 0-4-4L5 13a5 5 0 0 0 7 7l8-8M8 14l7-7" /></svg>
    </button>
  </>;
  const stop = <button className={`btn stop-response${docked ? " composer-stop" : ""}`} type="button" onClick={onStop} aria-label="Stop response"><span className="stop-icon" aria-hidden="true" />Stop</button>;
  return <form ref={form} className={`composer${dragging ? " drop-active" : ""}`} onSubmit={(event) => { event.preventDefault(); submit(); }}
    onDragOver={(event) => { if (policy?.enabled && !busy && !disabled && event.dataTransfer.types.includes("Files")) { event.preventDefault(); setDragging(true); } }}
    onDragLeave={(event) => { if (!event.currentTarget.contains(event.relatedTarget as Node)) setDragging(false); }}
    onDrop={(event) => { event.preventDefault(); setDragging(false); if (!busy && !disabled) addFiles(Array.from(event.dataTransfer.files)); }}>
    {context && <div className="composer-context" id={`${id}-context`}>{context}</div>}
    {contextUsage && <ContextGauge usage={contextUsage} />}
    {!!selected.length && <div className="attachment-tray" aria-label="Attached files">{selected.map((entry) => <div className={`attachment-card ${entry.state}`} key={entry.id}>
      <FilePreview file={entry.file} mime={entry.mime} /><div className="grow"><b className="attachment-name">{entry.file.name}</b><span className="attachment-meta">{formatFileSize(entry.file.size)} · {entry.state === "ready" ? "Ready" : entry.state === "failed" ? "Failed" : entry.state === "queued" ? "Waiting" : `Uploading ${entry.progress}%`}</span>
      {entry.state === "uploading" && <progress value={entry.progress} max={100} aria-label={`Uploading ${entry.file.name}`} />}
      {entry.error && <span className="attachment-error" role="alert">{entry.error}</span>}
      {(entry.state === "failed" || (entry.uploaded && Date.parse(entry.uploaded.expires_at) <= Date.now())) && <button className="btn ghost sm" type="button" disabled={busy} onClick={() => retryFile(entry.id)}>Retry upload</button>}
      </div><button className="btn ghost sm attachment-remove" type="button" aria-label={`Remove ${entry.file.name}`} disabled={busy} onClick={event => { toComposer(event.currentTarget); removeFile(entry.id); }}>×</button>
    </div>)}</div>}
    {error && <div className="upload-error" role="alert">{error}</div>}
    {expired && <div className="upload-error" role="alert">An upload expired. Retry it before sending.</div>}
    {docked ? <div className="composer-in docked">
      {field}
      <div className="composer-tools">
        {attach}
        {docked}
        <span className="composer-hint" id={`${id}-hint`}>{busy ? (onStop ? "Your reply continues if you close this tab." : busyHint ?? "Waiting for the assistant…") : "Enter to send"}</span>
        {busy && onStop ? stop : <button className="btn primary composer-send" type="submit" disabled={!canSend}>{busy && !busyHint ? "Sending…" : "Send"}</button>}
      </div>
    </div> : <>
      <div className="composer-in">
        {attach}
        {field}
        {busy && onStop ? stop : <button className="btn primary" type="submit" disabled={!canSend}>{busy && !busyHint ? "Sending…" : "Send"}</button>}
      </div>
      <div className="composer-hint">{busy ? (onStop ? "Your reply continues if you close this tab. Reopen to reconnect." : busyHint ?? "Waiting for the assistant…") : "Enter to send · Shift + Enter for a new line"}</div>
    </>}
  </form>;
}

const tokenCount = new Intl.NumberFormat();
const decimalTokens = /^\d+$/;

function ContextGauge({ usage }: { usage: ContextUsage }) {
  const description = useId();
  const { promptTokens = "0", windowTokens = "0" } = usage;
  if (!decimalTokens.test(promptTokens) || !decimalTokens.test(windowTokens)) return null;
  const prompt = BigInt(promptTokens);
  const window = BigInt(windowTokens);
  if (window <= 0n) return null;
  const used = `${usage.approximate ? "about " : ""}${tokenCount.format(prompt)}`;
  const capacity = tokenCount.format(window);
  return <div className="context-gauge">
    <span aria-hidden="true">Context <span className="context-gauge-count">{used} / {capacity} tokens</span></span>
    <meter aria-label="Context used for the last reply" aria-valuetext={`${used} of ${capacity} tokens`} aria-describedby={usage.toolOutputWithheld ? description : undefined}
      max={Number(window)} value={Number(prompt > window ? window : prompt)} />
    {usage.toolOutputWithheld && <span id={description}>Some older results no longer fit</span>}
  </div>;
}
