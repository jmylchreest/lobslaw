import { use, useId, type ReactNode } from "react";
import { HobPortrait, PortraitSlots } from "../../hearth/HobPortrait";
import type { SentencePart } from "../../hearth/schedule";
import "./job-summary.css";

// In the order of the drawn hobs: Bracken, Fern, Pip.
const TINTS = ["green", "peach", "blue"];

/** What is about to happen, in words, with the buttons that do it. */
export function JobSummary({ bot, sentence, runs, status, statusId, sending, note, children }: {
  bot: string; sentence: SentencePart[]; runs?: { at: string; label: string }[]; status?: ReactNode; statusId?: string; sending?: string; note: string; children: ReactNode;
}) {
  const title = useId();
  const tint = TINTS[(use(PortraitSlots).get(bot) ?? 0) % TINTS.length];
  return <aside className="hb-job-summary" aria-labelledby={title}>
    <div className="hb-job-summary-art" data-tint={tint}>{bot && <HobPortrait bot={bot} state="working" size={164} />}</div>
    <div className="hb-job-summary-body">
      <h2 id={title}>Summary</h2>
      <p className="hb-job-summary-sentence">{sentence.map((part, i) => part.strong ? <b key={i}>{part.text}</b> : part.text)}</p>
      <p className="hb-job-summary-status" id={statusId} role="status" tabIndex={-1}>{status}</p>
      {/* Always present, so sending is announced. */}
      <p className="sr-only" role="status">{sending}</p>
      {!!runs?.length && <ul aria-label="Next runs">{runs.map(run => <li key={run.at}><time dateTime={run.at}>{run.label}</time></li>)}</ul>}
      <p className="hb-job-summary-note">{note}</p>
      <div className="hb-job-actions">{children}</div>
    </div>
  </aside>;
}
