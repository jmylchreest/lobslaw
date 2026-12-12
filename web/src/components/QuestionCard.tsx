import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { api, type Clarification } from "../api";
import { requestID, useChatSessions } from "./ChatSessions";
import "./QuestionCard.css";

export function AnswerReceipt({ question }: { question?: Clarification }) {
  if (!question?.answer) return null;
  return <span className="answer-receipt"><strong>{question.question}</strong><span>{question.answer.text}</span></span>;
}

export function QuestionCard({ bot, question }: { bot: string; question: Clarification }) {
  const { sessions, answerDraft, stop } = useChatSessions();
  const session = sessions[bot];
  const draft = session?.answerDraft ?? "";
  const field = useRef<HTMLTextAreaElement>(null);
  const title = useId();
  const [now, setNow] = useState(Date.now);
  const submitting = useRef(false);
  const tooLong = Array.from(draft.trim()).length > 2000;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const attempt = useRef<NonNullable<Clarification["answer"]> | null>(null);
  const seconds = Math.max(0, Math.ceil((Date.parse(question.expires_at) - now) / 1000));
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);
  useLayoutEffect(() => {
    const card = field.current?.form;
    const room = card?.closest(".chat");
    return () => {
      if (!card?.contains(document.activeElement)) return;
      // Let the next approval take focus and never follow a route change.
      queueMicrotask(() => {
        if (room?.isConnected && document.activeElement === document.body) {
          room.querySelector<HTMLTextAreaElement>(".composer textarea")?.focus();
        }
      });
    };
  }, []);
  async function submit() {
    const text = draft.trim();
    if (!session?.turnId || !text || tooLong || !seconds || submitting.current) return;
    submitting.current = true;
    // Disabling the submit button would otherwise drop keyboard focus.
    field.current?.focus();
    setBusy(true);
    setError("");
    if (attempt.current?.text !== text) {
      attempt.current = { question_id: question.id, answer_id: requestID(), text };
    }
    try {
      await api.answerChatTurn(session.turnId, attempt.current);
      // The existing turn watcher owns the transition, including any later approval.
    } catch (e) {
      submitting.current = false;
      setBusy(false);
      setError((e as Error).message);
    }
  }
  return <form className="hob-question" aria-labelledby={title} onSubmit={e => { e.preventDefault(); void submit(); }}>
    <div className="question-heading"><strong>Needs your input</strong>
      <span role="timer">{seconds ? `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")} left` : "Expired"}</span>
    </div>
    <strong role="status" id={title}>{question.question}</strong>
    {question.reason && <span>{question.reason}</span>}
    {!!question.options?.length && <div className="question-actions">{question.options.map(choice =>
      <button type="button" key={choice} aria-pressed={choice === draft} disabled={busy || !seconds} onClick={() => {
        answerDraft(bot, choice);
        field.current?.focus();
      }}>{choice}</button>)}</div>}
    <textarea aria-label="Your answer" ref={field} placeholder="Type your answer…" rows={2} readOnly={busy || !seconds}
      value={draft} aria-invalid={tooLong} onChange={e => answerDraft(bot, e.target.value)} />
    {tooLong && <span role="alert">Shorten your answer to 2,000 characters or fewer.</span>}
    <small>Leave out passwords and private keys. If time runs out, work stops.</small>
    {error && <span role="alert">{error}</span>}
    <div className="question-actions">
      <button type="submit" disabled={tooLong || !draft.trim() || !seconds || busy}>{busy ? "Sending…" : "Send answer"}</button>
      <button type="button" disabled={busy} onClick={() => stop(bot)}>Stop work</button>
    </div>
  </form>;
}
