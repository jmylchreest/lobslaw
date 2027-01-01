import type { ApprovalPreviewJson, ConsoleConfirmationJson } from "../gen/lobslaw/v1/lobslaw_pb";
import { reveal, revealProse } from "../lib/hiddenText";

export type ApprovalAsk = Omit<ConsoleConfirmationJson, "promptId"> & { id: string; reason: string };

export function ApprovalPreview({ preview, name = "Your hob" }: { preview: ApprovalPreviewJson; name?: string }) {
  return <>
    <p>{revealProse(preview.actor || name)} wants to {revealProse(preview.label || "act on")} {reveal(preview.target || "")}</p>
    {preview.body && <blockquote className="ask-quote">{revealProse(preview.body)}</blockquote>}
    {preview.fields?.map((field, i) => <div key={i}><b>{reveal(field.label || "Details")}</b><pre className="ask-what">{revealProse(field.value || "")}</pre></div>)}
  </>;
}

export function approvalOutcome(decision?: string) {
  if (decision === "approved") return "Approved";
  if (decision === "denied") return "Denied";
  if (decision === "timed_out") return "Expired";
  return "Needs your approval";
}
