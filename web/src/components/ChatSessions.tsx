import { createContext, useCallback, use, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { ApprovalAsk } from "./ApprovalPreview";
import type { ConsoleConfirmationJson } from "../gen/lobslaw/v1/lobslaw_pb";
import { ApiError, api, botReply, type ChatTurn, type ContextUsage, type ReportReference, type TaskMessage, type ToolReceipt } from "../api";
import { inTime } from "../lib/inTime";
import { useFeedback } from "./Motion";
import type { MessageFile } from "../uploads";
import { useUploadAcceptance } from "./Uploads";

export interface ChatMessage {
  kind: "said"; id: string; from: "me" | "bot"; text: string; at: number;
  durableTurnId?: string; journalReplyId?: string; debugOnly?: boolean;
  notice?: boolean; animate?: boolean; pending?: boolean; recovered?: boolean;
  tools?: string[]; attempts?: string[]; tokens?: number; cost?: number; sessionId?: string;
  transcript?: TaskMessage[]; receipts?: ToolReceipt[];
  approvals?: ConsoleConfirmationJson[];
  files?: MessageFile[];
  /** The Hearth job a message was sent about. */
  job?: string;
}
interface ReplyContext {
  id: string;
  durableId?: string;
  usage?: ContextUsage;
}
interface ChatSession {
  messages: ChatMessage[]; historyLoaded: boolean; busy: boolean; working: boolean; draft: string;
  /** The report the draft asks about. */
  report?: ReportReference;
  partial: string; liveReply: { id: string; at: number } | null; turnId: string | null;
  notice: string; error: Error | null; reconnecting: boolean;
  /** The last turn stopped before finishing (restart or lost journal), so it can be continued rather than resent. */
  interrupted: boolean;
  /** The interrupted turn has a usable checkpoint, so its reply can be resumed instead of resent. */
  resumable: boolean;
  /** How many requests the model works through before ours; null unless a "queued" event says otherwise. */
  ahead: number | null;
  contextUsage?: ContextUsage;
  /** The turn whose reply the meter describes. */
  contextTurnId?: string;
  replyContext?: ReplyContext;
  discoveredReply?: ReplyContext;
  ask: ApprovalAsk | null;
  /** Unsent messages written away from this composer, such as about one job. */
  asides?: Record<string, Aside>;
}
export interface Aside { text: string; refused?: string; unsure?: string; about?: string }

const UNCONFIRMED_SEND = "Couldn't confirm this was sent.";
/** A send may have arrived, even if its repeat was refused. */
export const isUnconfirmed = (error: Error | null | undefined) => !!error?.message.startsWith(UNCONFIRMED_SEND);
/** A server or proxy failure may follow the message being taken. */
export const sendRefused = (error: unknown) => error instanceof ApiError && error.status !== 408 && error.status < 500;
/** A send not yet accepted, whose ID a repeat reuses. */
interface Unaccepted { id: string; box: string; botId: string; text: string; uploadIDs: string[]; from?: string; stop?: boolean; failure: Error; looking: AbortController }

/** Clears an accepted aside, unless newer words have replaced it. */
export function takenAside(asides: ChatSession["asides"], key: string, sent: string, id?: string): ChatSession["asides"] {
  const { [key]: held, ...others } = asides ?? {};
  if (!held) return asides;
  if (held.text.trim() === sent.trim()) return others;
  // A note about another send stays.
  return held.about && held.about !== id ? asides : { ...others, [key]: { text: held.text } };
}
const empty: ChatSession = { messages: [], historyLoaded: false, busy: false, working: false, draft: "", partial: "", liveReply: null, turnId: null, notice: "", ahead: null, error: null, interrupted: false, resumable: false, ask: null, reconnecting: false };

const workingNotice = "Working on a reply. You can safely close this tab.";

/** Sent when the reader chooses to continue an interrupted reply instead of resending it. */
export const CONTINUE_INTERRUPTED = "Your last reply was interrupted before it finished. Check this conversation for what already happened, do not repeat any action that already ran, and carry on from where you stopped.";

/** A queued turn's position: only the count, never whose requests are ahead; an unreadable count reads as working. */
export function queuePosition(data: Record<string, unknown>): { ahead: number | null; notice: string } {
  const queued = Number(data.ahead ?? 0);
  if (!Number.isInteger(queued) || queued < 0) return { ahead: null, notice: workingNotice };
  return { ahead: queued, notice: `Waiting for the model: ${queued} ${queued === 1 ? "request" : "requests"} ahead of yours.` };
}

/** Keep local attachments and receipts, but display each durable message once. */
export function mergeHistory(history: ChatMessage[], live: ChatMessage[], latest: string | null) {
  const taken = new Set<string>();
  const newest = live.filter(m => m.id === `message-${latest}` || m.id === `reply-${latest}`);
  const tail = history.filter(m => !m.debugOnly).slice(-2);
  const pair = newest.length === 2 && tail.length === 2 && newest.every((m,i) => m.from === tail[i].from && m.text === tail[i].text.trim() && (!m.durableTurnId || !tail[i].durableTurnId || m.durableTurnId === tail[i].durableTurnId));
  const merged = history.map(m => {
    const match = !m.debugOnly && live.find(n => !taken.has(n.id) && n.from === m.from && n.text === m.text.trim() && (m.durableTurnId && m.durableTurnId === n.durableTurnId || pair && tail.includes(m) && newest.includes(n)));
    if (!match) return m;
    taken.add(match.id);
    return { ...match, files: match.files ?? m.files, approvals: match.approvals ?? m.approvals, durableTurnId: m.durableTurnId ?? match.durableTurnId };
  });
  merged.push(...live.filter(message => !taken.has(message.id)));
  let lastAt = -Infinity;
  return merged.map(message => {
    lastAt = Math.max(lastAt, message.at);
    return message.at === lastAt ? message : { ...message, at: lastAt };
  });
}
const ChatContext = createContext<{
  sessions: Record<string, ChatSession>;
  /** `keep` spares the composer: true, or the sent aside's key. */
  send: (botId: string, text: string, name: string, uploadIDs?: string[], files?: MessageFile[], report?: ReportReference, job?: string, keep?: boolean | string) => Promise<void>;
  aside: (botId: string, key: string, text: string) => void;
  /** Continues an interrupted turn from its saved checkpoint instead of resending the message. */
  resume: (botId: string, name: string) => Promise<void>;
  stop: (botId: string) => void;
  recover: (botId: string, name: string) => Promise<void>;
  history: (botId: string, messages: ChatMessage[]) => void;
  cleared: (botId: string) => void;
  answered: (botId: string, promptId: string, approve?: boolean) => void;
  draft: (botId: string, value: string) => void;
  viewing: (botId: string) => () => void;
} | null>(null);

const AskContext = createContext<Record<string, Pick<ChatSession, "ask">>>({});
const ReportContext = createContext<{ reports: Record<string, ReportReference>; attach: (botId: string, report?: ReportReference) => void }>({ reports: {}, attach: () => {} });

function requestID() {
  const bytes = new Uint8Array(16); crypto.getRandomValues(bytes);
  return `chat-${Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("")}`;
}
const pause = (signal: AbortSignal, ms = 1200) => new Promise<void>((resolve) => {
  const done = () => { clearTimeout(timer); signal.removeEventListener("abort", done); resolve(); };
  const timer = window.setTimeout(done, ms); signal.addEventListener("abort", done, { once: true });
});

function nextMessageTime(messages: ChatMessage[], at: number) {
  return Math.max(at, (messages.at(-1)?.at ?? -Infinity) + 1);
}

/** Stored history and the journal can arrive in either order. Show a meter only
 * when we can match it to the last visible answer. */
export function contextForMessages(messages: ChatMessage[], shown?: ReplyContext, discovered?: ReplyContext) {
  const last = [...messages].reverse().find(m => m.from === "bot" && !m.debugOnly && !m.notice);
  const matches = (reply: ReplyContext | undefined) => reply && last &&
    (last.id === `reply-${reply.id}` || last.journalReplyId === reply.id || !!reply.durableId && last.durableTurnId === reply.durableId);
  const reply = matches(shown) ? shown : matches(discovered) ? discovered : undefined;
  return { contextUsage: reply?.usage, contextTurnId: reply?.id };
}

type TurnSnapshot = Pick<ChatTurn, "id" | "created_at" | "state" | "order"> & Partial<Pick<ChatTurn, "updated_at">>;
// UTC strings from the gateway retain sub-millisecond precision, unlike Date.parse.
const precise = (value: string) => value.replace(/(?:\.(\d+))?Z$/, (_, fraction = "") => `.${fraction.padEnd(9, "0")}Z`);
// Only permanent refusals suppress Resume; 429 leaves the checkpoint available.
const resumeRefused = (error: unknown) => error instanceof ApiError && [400, 401, 403, 404, 409].includes(error.status);
const RESUME_CHECKS = 6;
const RESUME_BUDGET = 40_000;
const RESUME_READ_TIMEOUT = 5_000;
interface ResumeAttempt { id: string; version: string; refused?: Error; deferred?: Error; stop: boolean; reconciling?: boolean; stopUnapplied?: boolean }
export function classifyResume(attempt: ResumeAttempt, snapshot: ChatTurn) {
  if (snapshot.id !== attempt.id) return "other";
  const version = precise(snapshot.updated_at), original = precise(attempt.version);
  return version > original ? "newer" : version === original ? "unchanged" : "older";
}
const pendingStopNotice = "Stop will apply if the reply resumes.";
const unappliedStopNotice = "Couldn't confirm the resume, so Stop wasn't applied. Press Stop again if the reply is running.";
const activeTurn = (turn: Pick<ChatTurn, "state">) => turn.state === "running" || turn.state === "waiting";

export function supersededTurn(shown: TurnSnapshot | undefined, turn: TurnSnapshot) {
  if (!shown) return false;
  if (shown.id === turn.id) {
    // A resumed reply keeps its id, so interrupted copies yield to newer snapshots in any state.
    const newer = !shown.updated_at || !turn.updated_at || precise(turn.updated_at) > precise(shown.updated_at);
    return !activeTurn(shown) && !(shown.state === "interrupted" && (newer || turn.state === "interrupted" && turn.updated_at === shown.updated_at));
  }
  if (shown.order || turn.order) return (turn.order ?? 0) < (shown.order ?? 0);
  // Older gateways supplied only a wall-clock timestamp.
  const a = precise(turn.created_at), b = precise(shown.created_at);
  return a === b ? turn.id < shown.id : a < b;
}

/** Network failures, timeouts, throttling and server errors may pass. A refusal such as
 * 401, 403 or 404 will not, so it waits for the conversation to be opened again. */
export function retryableDiscoveryError(error: unknown) {
  return !(error instanceof ApiError) || error.status === 408 || error.status === 429 || error.status >= 500;
}

export function acknowledgePrompt(ask: ChatSession["ask"], promptId: string, approve = true) {
  return ask?.id === promptId ? { ...ask, decision: approve ? "approved" : "denied" } : ask;
}

/** Browser connections observe server-owned turns. Unmounting only stops polling. */
export function ChatSessionsProvider({ children }: { children: ReactNode }) {
  const [sessions, setSessions] = useState<Record<string, ChatSession>>({});
  const watchers = useRef(new Map<string, AbortController>());
  const discovered = useRef(new Set<string>());
  const discovering = useRef(new Set<string>());
  const discoveryReads = useRef(new Map<string, AbortController>());
  const loadedHistory = useRef(new Set<string>());
  // Discovery that could not read the current attempt tries again, with backoff.
  const retries = useRef(new Map<string, { timer?: number; attempt: number }>());
  const recoverRef = useRef<(botId: string, name: string) => Promise<void>>(async () => {});
  const newest = useRef(new Map<string, ChatTurn>());
  const attempts = useRef(new Map<string, ResumeAttempt>());
  // The running reply an undelivered Stop was meant for, kept apart from the attempt's stale-read check.
  const unsentStop = useRef(new Map<string, string>());
  const creating = useRef(new Map<string, boolean>());
  const unaccepted = useRef(new Map<string, Unaccepted>());
  const mounted = useRef(true);
  const conversation = useRef<string | null>(null);
  const viewing = useCallback((botId: string) => {
    conversation.current = botId;
    return () => { if (conversation.current === botId) conversation.current = null; };
  }, []);
  const notify = useFeedback();
  const acceptUploads = useUploadAcceptance();
  const update = useCallback((id: string, fn: (session: ChatSession) => ChatSession) => {
    if (mounted.current) setSessions((current) => ({ ...current, [id]: fn(current[id] ?? empty) }));
  }, []);
  useEffect(() => {
    mounted.current = true;
    const active = watchers.current;
    const pending = retries.current;
    const reads = discoveryReads.current;
    const unsure = unaccepted.current;
    return () => {
      mounted.current = false;
      for (const retry of pending.values()) window.clearTimeout(retry.timer);
      pending.clear();
      for (const controller of active.values()) controller.abort();
      active.clear();
      for (const controller of reads.values()) controller.abort();
      reads.clear();
      for (const sent of unsure.values()) sent.looking.abort();
    };
  }, []);

  // The server has this turn, so nothing of it is unsent.
  const settle = useCallback((botId: string, turn: ChatTurn) => {
    for (const [content, sent] of unaccepted.current) {
      if (sent.botId !== botId || sent.id !== turn.id) continue;
      unaccepted.current.delete(content);
      sent.looking.abort();
      acceptUploads(sent.box, sent.uploadIDs);
      update(botId, (s) => ({ ...s, error: s.error === sent.failure ? null : s.error,
        asides: sent.from ? takenAside(s.asides, sent.from, sent.text, sent.id) : s.asides,
        draft: !sent.from && s.draft.trim() === sent.text.trim() ? "" : s.draft }));
      if (sent.stop && activeTurn(turn)) void api.stopChatTurn(turn.id).catch((error: Error) => update(botId, (s) => ({ ...s, error })));
    }
  }, [acceptUploads, update]);

  // An older turn joins the conversation without taking it over.
  const recall = useCallback((botId: string, turn: ChatTurn) => update(botId, (s) => {
    const data = turn.data ?? {}, serverId = data.turnId ?? data.turn_id;
    const durableTurnId = typeof serverId === "string" ? serverId : undefined;
    const reply = turn.event === "reply" || turn.event === "final" ? botReply(data) : undefined;
    let messages = s.messages;
    const add = (from: ChatMessage["from"], id: string, text: string) => {
      if (!text.trim() || messages.some((m) => m.id === id || !!durableTurnId && m.from === from && m.durableTurnId === durableTurnId)) return;
      messages = [...messages, { kind: "said", id, from, text, at: nextMessageTime(messages, Date.parse(turn.created_at)), recovered: true, durableTurnId, files: from === "me" ? turn.files : undefined }];
    };
    add("me", `message-${turn.id}`, turn.message);
    if (reply) add("bot", `reply-${turn.id}`, String(reply.text ?? data.reply ?? ""));
    return { ...s, messages };
  }), [update]);

  const apply = useCallback((botId: string, turn: ChatTurn, recovered: boolean) => {
    const at = new Date(turn.created_at).getTime();
    const replyId = `reply-${turn.id}`;
    if (!mounted.current || supersededTurn(newest.current.get(botId), turn)) return false;
    settle(botId, turn);
    const newAttempt = newest.current.get(botId)?.id !== turn.id;
    newest.current.set(botId, turn);
    update(botId, (s) => {
      let messages = s.messages;
      const data = turn.data ?? {};
      const serverId = data.turnId ?? data.turn_id;
      const durableTurnId = typeof serverId === "string" ? serverId : undefined;
      const recordedReply = String(data.text ?? data.reply ?? "");
      const tail = messages.filter(m=>!m.debugOnly && m.id.startsWith("stored-")).slice(-2);
      const recordedPair = recovered && s.historyLoaded && turn.state === "completed" && tail[0]?.from === "me" && tail[0]?.text === turn.message.trim() && tail[1]?.from === "bot" && tail[1]?.text === recordedReply.trim() && (!durableTurnId || !tail[0].durableTurnId || durableTurnId === tail[0].durableTurnId);
      const inTranscript = (from: ChatMessage["from"], text: string) => !!durableTurnId && messages.some(m=>m.id.startsWith("stored-") && !m.debugOnly && m.durableTurnId===durableTurnId && m.from===from && m.text===text.trim());
      if (!messages.some((message) => message.id === `message-${turn.id}`) && !recordedPair && !inTranscript("me",turn.message)) {
        messages = [...messages, { kind: "said", id: `message-${turn.id}`, from: "me", text: turn.message, at: nextMessageTime(messages, at), recovered, animate: !recovered, files: turn.files, durableTurnId }];
      }
      if (durableTurnId) {
        const local = messages.find(m => m.id === `message-${turn.id}`);
        if (local && inTranscript("me", turn.message)) {
          messages = messages.filter(m => m !== local).map(m =>
            m.id.startsWith("stored-") && m.from === "me" && m.durableTurnId === durableTurnId && m.text === turn.message.trim()
              ? { ...local, at: m.at, files: local.files ?? m.files, durableTurnId }
              : m);
        }
        messages = messages.map(m => {
          if (m.id === `message-${turn.id}`) return { ...m, durableTurnId };
          if (m.from === "me" && m.durableTurnId === durableTurnId && turn.files?.some(f => f.preview_jpeg) && !m.files?.some(f => f.file || f.preview_jpeg)) return { ...m, files: turn.files };
          return m;
        });
      }
      const active = activeTurn(turn);
      // Another turn says nothing about a send still in doubt.
      const doubt = isUnconfirmed(s.error) ? s.error : null;
      const common = { ...s, messages, turnId: turn.id, busy: active, working: active, reconnecting: false, error: doubt, interrupted: false, resumable: false, ahead: null,
        partial: active && !newAttempt ? s.partial : "",
        liveReply: active ? { id: replyId, at: nextMessageTime(messages, at + 1) } : null };
      if (turn.event === "needs_confirmation" && active) return { ...common, notice: "Your approval is needed to continue.", ask: {
        preview: data.preview as ApprovalAsk["preview"],
        id: String(data.promptId ?? data.prompt_id ?? ""), reason: String(data.reason ?? ""), action: String(data.action ?? ""), resource: String(data.resource ?? ""),
      } };
      if (active && turn.event === "queued") return { ...common, ask: s.ask?.decision ? s.ask : null, ...queuePosition(data) };
      if (active) return { ...common, ask: s.ask?.decision ? s.ask : null, partial: turn.event === "delta" ? String(data.text ?? "") : common.partial, notice: workingNotice };
      if (turn.event === "reply" || turn.event === "final") {
        const reply = botReply(data);
        const text = String(reply.text ?? data.reply ?? "");
        if (!text.trim()) return { ...common, ask: null, error: new Error("The node finished without a reply. Inspect the conversation before sending again.") };
        if (!messages.some((m) => m.id === replyId) && !recordedPair && !inTranscript("bot",text)) {
          messages = [...messages, { kind: "said", id: replyId, from: "bot", text, at: nextMessageTime(messages, at + 1), recovered, animate: !recovered, durableTurnId,
            tools: reply.toolsUsed, attempts: reply.toolsAttempted, tokens: Number(reply.tokensUsed ?? 0), cost: Number(reply.costUsd ?? 0),
            approvals: reply.approvals, sessionId: reply.sessionId, transcript: reply.transcript, receipts: reply.receipts }];
        }
        const replyContext = { id: turn.id, durableId: durableTurnId, usage: reply.contextUsage };
        // A text-pair match can lack a transcript identifier.
        if (recordedPair) {
          messages = messages.map(m => m === tail[1] ? { ...m, journalReplyId: turn.id } : m);
        }
        return { ...common, messages, replyContext, ...contextForMessages(messages, replyContext, s.discoveredReply), ask: null, notice: "Reply received." };
      }
      if (turn.event === "accepted") return { ...common, ask: null, notice: String(data.message ?? "Message joined an active turn."), messages: [...messages.filter((m) => m.id !== replyId), { kind: "said", id: replyId, from: "bot", text: String(data.message ?? "Message accepted."), at: at + 1, notice: true, debugOnly: true }] };
      return { ...common, ask: null, notice: "Reply interrupted.", interrupted: turn.state === "interrupted", resumable: turn.state === "interrupted" && !!turn.checkpoint_available && !turn.checkpoint_uncertain, error: new Error(String(data.message ?? "The reply was interrupted. Review the conversation before sending again.")) };
    });
    return true;
  }, [settle, update]);

  const stopTurn = useCallback((botId: string, id: string) => {
    const controller = watchers.current.get(botId);
    void api.stopChatTurn(id).then((turn) => {
      if (watchers.current.get(botId) !== controller || !apply(botId, turn, false)) return;
      controller?.abort();
      watchers.current.delete(botId);
      window.dispatchEvent(new CustomEvent("lobslaw:chat-completed", { detail: botId }));
    }).catch((error: Error) => {
      const latest = newest.current.get(botId);
      if (watchers.current.get(botId) === controller && latest?.id === id && activeTurn(latest)) {
        update(botId, (s) => ({ ...s, error, interrupted: false, resumable: false }));
      }
    });
  }, [apply, update]);

  const adopt = useCallback((botId: string, turn: ChatTurn, recovered: boolean) => {
    const attempt = attempts.current.get(botId);
    const kind = attempt && classifyResume(attempt, turn);
    if (kind === "older") return false;
    if (kind === "unchanged" && attempt?.refused) {
      update(botId, s => ({ ...s, busy: false, working: false, resumable: false, error: attempt.stopUnapplied ? new Error(unappliedStopNotice) : attempt.stop ? new Error(pendingStopNotice) : attempt.refused!,
        notice: attempt.stopUnapplied ? unappliedStopNotice : attempt.stop ? pendingStopNotice : "Reply interrupted." }));
      return false;
    }
    // Attempt snapshots use their pinned version instead of the cached interrupted copy.
    if (kind === "newer" || kind === "unchanged") newest.current.delete(botId);
    if (!apply(botId, turn, recovered)) return false;
    if (kind === "newer" && attempt?.stopUnapplied) unsentStop.current.set(botId, turn.id);
    if (kind === "newer" || kind === "other") {
      attempts.current.delete(botId);
      if (kind === "newer" && attempt?.stop && activeTurn(turn)) stopTurn(botId, turn.id);
      if (attempt) attempt.stop = false;
    } else if (attempt) {
      const notice = attempt.stopUnapplied ? unappliedStopNotice : attempt.stop ? pendingStopNotice : undefined;
      const error = notice ? new Error(notice) : attempt.deferred;
      if (error) update(botId, s => ({ ...s, error, notice: notice ?? error.message }));
    }
    // Every snapshot of that running reply still says Stop was never sent, until it ends.
    if (unsentStop.current.get(botId) === turn.id && activeTurn(turn)) update(botId, s => ({ ...s, error: new Error(unappliedStopNotice), notice: unappliedStopNotice }));
    else unsentStop.current.delete(botId);
    return true;
  }, [apply, stopTurn, update]);

  const watch = useCallback(async (botId: string, initial: ChatTurn, name: string, controller: AbortController, recovered: boolean) => {
    let turn = initial;
    let displayed = "";
    while (!controller.signal.aborted && mounted.current) {
      const version = `${turn.updated_at}:${turn.state}:${turn.event}:${turn.data?.promptId ?? turn.data?.prompt_id ?? ""}`;
      if (displayed !== version) {
        if (!adopt(botId, turn, recovered)) break;
        displayed = version;
      }
      if (!activeTurn(turn)) {
        const onScreen = conversation.current === botId && document.visibilityState === "visible";
        if (!recovered && !onScreen) notify(turn.state === "completed" ? `${name} replied` : `${name}'s reply was interrupted`);
        window.dispatchEvent(new CustomEvent("lobslaw:chat-completed", { detail: botId }));
        break;
      }
      await pause(controller.signal);
      if (controller.signal.aborted) break;
      try {
        turn = await api.chatTurn(turn.id, controller.signal);
        if (controller.signal.aborted || !mounted.current) break;
        update(botId, (s) => s.reconnecting ? { ...s, reconnecting: false } : s);
      }
      catch (error) {
        if (controller.signal.aborted || !mounted.current) break;
        if (error instanceof ApiError && [401, 403, 404].includes(error.status)) {
          update(botId, (s) => ({ ...s, busy: false, working: false, liveReply: null, ask: null, error, interrupted: false, resumable: false, reconnecting: false }));
          break;
        }
        update(botId, (s) => ({ ...s, reconnecting: true, notice: "Reconnecting… your reply continues on the server." }));
      }
    }
    if (watchers.current.get(botId) === controller) watchers.current.delete(botId);
  }, [adopt, notify, update]);

  // Looks for a lost send until twenty looks find nothing.
  const confirm = useCallback(async (botId: string, name: string, sent: Unaccepted) => {
    const { signal } = sent.looking;
    let missing = 0;
    for (let wait = 1200; !signal.aborted && missing < 20; wait = Math.min(wait * 2, 30_000)) {
      await pause(signal, wait);
      if (signal.aborted) return;
      try {
        const turn = await api.chatTurn(sent.id, AbortSignal.any([signal, inTime()]));
        if (signal.aborted) return;
        const busy = watchers.current.has(botId);
        // A running reply needs watching, so wait until we can.
        if (busy && activeTurn(turn)) continue;
        const older = busy || supersededTurn(newest.current.get(botId), turn);
        settle(botId, turn);
        if (older) return recall(botId, turn);
        const controller = new AbortController();
        watchers.current.set(botId, controller);
        await watch(botId, turn, name, controller, false);
        return;
      } catch (error) {
        if (!(error instanceof ApiError)) continue;
        if (error.status === 401 || error.status === 403) return;
        // It may still be on its way, not refused.
        if (error.status === 404) missing++;
      }
    }
  }, [settle, recall, update, watch]);

  const restoreReply = useCallback((botId: string, latest: Awaited<ReturnType<typeof api.latestChatTurn>>) => {
    if (!latest.reply_turn_id) return;
    const discoveredReply = { id: latest.reply_turn_id, durableId: latest.reply_durable_turn_id, usage: latest.reply_context_usage ?? undefined };
    update(botId, (s) => ({ ...s, discoveredReply, ...contextForMessages(s.messages, s.replyContext, discoveredReply) }));
  }, [update]);

  const retryDiscovery = useCallback((botId: string, name: string, error: unknown) => {
    // Undiscovered either way, so reopening the conversation looks it up afresh.
    discovered.current.delete(botId);
    if (!retryableDiscoveryError(error)) {
      window.clearTimeout(retries.current.get(botId)?.timer);
      retries.current.delete(botId);
      return;
    }
    const retry = retries.current.get(botId) ?? { attempt: 0 };
    if (retry.timer !== undefined || !mounted.current) return;
    retry.timer = window.setTimeout(() => {
      retry.timer = undefined;
      if (mounted.current) void recoverRef.current(botId, name);
    }, Math.min(1200 * 2 ** retry.attempt, 30_000));
    retry.attempt++;
    retries.current.set(botId, retry);
  }, []);

  const recover = useCallback(async (botId: string, name: string) => {
    if (discovering.current.has(botId)) return;
    discovering.current.add(botId);
    const reading = new AbortController();
    discoveryReads.current.set(botId, reading);
    try {
      let fallback: Awaited<ReturnType<typeof api.latestChatTurn>> | undefined;
      let refreshError: unknown;
      let refreshFailed = false;
      while (mounted.current && !discovered.current.has(botId) && !watchers.current.has(botId)) {
        discovered.current.add(botId);
        const latest = await api.latestChatTurn(botId, undefined, reading.signal).catch(error => {
          if (!fallback) throw error;
          // The invalidated answer still names the newest reply, but its attempt
          // may be stale: keep the reply metadata, watch nothing, and read again later.
          refreshFailed = true;
          refreshError = error;
          return { ...fallback, turn: null };
        });
        if (!mounted.current) break;
        if (!discovered.current.has(botId)) {
          fallback = latest;
          continue;
        }
        restoreReply(botId, latest);
        if (refreshFailed) {
          retryDiscovery(botId, name, refreshError);
          break;
        }
        if (retries.current.get(botId)?.timer === undefined) retries.current.delete(botId);
        if (watchers.current.has(botId)) {
          // Send will refresh after releasing its watcher.
          discovered.current.delete(botId);
          break;
        }
        if (!latest.turn) break;
        const controller = new AbortController();
        watchers.current.set(botId, controller);
        await watch(botId, latest.turn, name, controller, true);
        if (watchers.current.get(botId) === controller) watchers.current.delete(botId);
        if (attempts.current.has(botId)) {
          discovered.current.delete(botId);
          break;
        }
      }
    } catch (error) { retryDiscovery(botId, name, error); }
    finally { discovering.current.delete(botId); discoveryReads.current.delete(botId); }
  }, [restoreReply, retryDiscovery, watch]);
  recoverRef.current = recover;

  const send = useCallback(async (botId: string, text: string, name: string, uploadIDs: string[] = [], files: MessageFile[] = [], report?: ReportReference, job?: string, keep: boolean | string = false) => {
    const from = typeof keep === "string" ? keep : undefined;
    if ((!text.trim() && !uploadIDs.length) || watchers.current.has(botId)) return;
    attempts.current.delete(botId);
    unsentStop.current.delete(botId);
    const controller = new AbortController();
    watchers.current.set(botId, controller);
    creating.current.set(botId, false);
    update(botId, (s) => ({ ...s, turnId: null, busy: true, working: true, ask: null, error: from && isUnconfirmed(s.error) ? s.error : null, interrupted: false, resumable: false, notice: "Sending your message…",
      asides: from && s.asides?.[from] ? { ...s.asides, [from]: { text: s.asides[from].text } } : s.asides }));
    const box = from ?? (botId ? `bot:${botId}` : "assistant");
    const content = JSON.stringify([box, botId, text, uploadIDs, report, job]);
    const before = unaccepted.current.get(content);
    before?.looking.abort();
    unaccepted.current.delete(content);
    const id = before?.id ?? requestID();
    const create = () => api.createChatTurn(id, botId, text, undefined, uploadIDs, report, job, inTime());
    let accepted = false, unsure = isUnconfirmed(before?.failure);
    try {
      // Retrying the same id recovers a lost creation response, never a second turn.
      let turn: ChatTurn;
      try { turn = await create(); }
      catch (error) {
        if (error instanceof ApiError && error.status === 409) {
          // Track the other reply apart; this one is still being looked for.
          if (unsure) {
            discovered.current.delete(botId);
            throw error;
          }
          const latest = await api.latestChatTurn(botId, undefined, inTime()).catch(() => { throw error; });
          restoreReply(botId, latest);
          creating.current.delete(botId);
          if (latest.turn && !supersededTurn(newest.current.get(botId), latest.turn)) {
            await watch(botId, latest.turn, name, controller, true);
            if (activeTurn(latest.turn)) return;
          }
          throw error;
        }
        if (sendRefused(error)) throw error;
        unsure = true;
        if ((error as Error).name === "TimeoutError") throw error;
        try { turn = await create(); }
        catch (again) {
          turn = await api.chatTurn(id, inTime()).catch(() => { throw again; });
        }
      }
      if (!mounted.current) return;
      accepted = true;
      const shouldStop = creating.current.get(botId);
      creating.current.delete(botId);
      acceptUploads(box, uploadIDs);
      update(botId, (s) => ({ ...s, draft: keep ? s.draft : "", asides: from ? takenAside(s.asides, from, text) : s.asides, messages: [...s.messages, { kind: "said", id: `message-${turn.id}`, from: "me", text, at: nextMessageTime(s.messages, Date.parse(turn.created_at)), animate: true, files, job }] }));
      // A repeat can answer with a turn since passed.
      if (supersededTurn(newest.current.get(botId), turn)) recall(botId, turn);
      const watching = watch(botId, turn, name, controller, false);
      if (shouldStop && activeTurn(turn)) stopTurn(botId, turn.id);
      await watching;
    } catch (error) {
      if (!mounted.current) return;
      const unsent = !accepted;
      // An earlier try may still land, whatever became of the repeat.
      const { message } = error as Error;
      const failure = !unsent || !unsure ? error as Error : new Error(sendRefused(error) ? `${UNCONFIRMED_SEND} Trying again was refused: ${message}` : UNCONFIRMED_SEND);
      if (unsent) {
        const sent: Unaccepted = { id, box, botId, text, uploadIDs, from, stop: creating.current.get(botId), failure, looking: new AbortController() };
        unaccepted.current.set(content, sent);
        if (unsure) void confirm(botId, name, sent);
      }
      // An unsent aside says so where it was written.
      const aside = unsent ? from : undefined;
      update(botId, (s) => ({ ...s, turnId: newest.current.get(botId)?.id ?? null, busy: false, working: false, liveReply: null, error: aside ? s.error : failure,
        asides: aside ? { ...s.asides, [aside]: { text: s.asides?.[aside]?.text ?? text, about: id, ...(unsure ? { unsure: failure.message } : { refused: message }) } } : s.asides }));
    } finally {
      if (watchers.current.get(botId) === controller) {
        watchers.current.delete(botId);
        creating.current.delete(botId);
      }
      if (mounted.current) void recover(botId, name);
    }
  }, [update, watch, acceptUploads, recover, restoreReply, stopTurn, confirm, recall]);

  const resume = useCallback(async (botId: string, name: string) => {
    if (watchers.current.has(botId)) return;
    const turn = newest.current.get(botId);
    if (!turn) return;
    const controller = new AbortController();
    watchers.current.set(botId, controller);
    const attempt: ResumeAttempt = { id: turn.id, version: turn.updated_at, stop: false, reconciling: true };
    attempts.current.set(botId, attempt);
    unsentStop.current.delete(botId);
    update(botId, (s) => ({ ...s, busy: true, working: true, ask: null, error: null, resumable: false, notice: "Resuming your reply…" }));
    try {
      const resumed = await api.resumeChatTurn(turn.id);
      if (!mounted.current) return;
      // An acknowledged claim is authoritative whatever the gateway's clock says, unlike a read-back.
      const stop = attempt.stop;
      attempt.stop = false;
      attempts.current.delete(botId);
      newest.current.delete(botId);
      const watching = watch(botId, resumed, name, controller, false);
      if (stop && activeTurn(resumed)) stopTurn(botId, resumed.id);
      await watching;
    } catch (error) {
      if (!mounted.current || controller.signal.aborted) return;
      if (resumeRefused(error)) attempt.refused = error as Error;
      else if (error instanceof ApiError && error.status === 429) attempt.deferred = error;
      else update(botId, (s) => ({ ...s, notice: attempt.stop ? pendingStopNotice : "Couldn't confirm the resume. Checking the conversation…" }));
      const deadline = Date.now() + RESUME_BUDGET;
      let snapshot: ChatTurn | undefined;
      for (let check = 0; check < (attempt.refused || attempt.deferred ? 1 : RESUME_CHECKS); check++) {
        if (Date.now() >= deadline) break;
        if (check) await pause(controller.signal, Math.min(1200 * 2 ** (check - 1), Math.max(0, deadline - Date.now())));
        if (!mounted.current || controller.signal.aborted || Date.now() >= deadline) break;
        const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(Math.min(RESUME_READ_TIMEOUT, deadline - Date.now()))]);
        const read = await api.chatTurn(turn.id, signal).catch(() => undefined);
        if (!mounted.current || controller.signal.aborted) return;
        const kind = read && classifyResume(attempt, read);
        if (!read || kind === "older") continue;
        snapshot = read;
        if (kind !== "unchanged") break;
      }
      if (!mounted.current || controller.signal.aborted) return;
      if (!snapshot && attempt.deferred) snapshot = turn;
      if (snapshot) await watch(botId, snapshot, name, controller, false);
      else update(botId, (s) => ({ ...s, busy: false, working: false, resumable: false,
        notice: attempt.stop ? pendingStopNotice : s.notice,
        error: attempt.refused ?? attempt.deferred ?? new Error("Couldn't confirm the resume. Check the conversation before trying again.") }));
    } finally {
      // Stop belongs only to this reconciliation, never to a later resume on another device.
      attempt.reconciling = false;
      if (attempt.stop) {
        attempt.stop = false;
        attempt.stopUnapplied = true;
        update(botId, s => ({ ...s, error: new Error(unappliedStopNotice), notice: unappliedStopNotice }));
      }
      if (watchers.current.get(botId) === controller) {
        watchers.current.delete(botId);
      }
      if (attempts.current.has(botId)) discovered.current.delete(botId);
      if (mounted.current) void recover(botId, name);
    }
  }, [update, watch, recover, stopTurn]);

  const stop = useCallback((botId: string) => {
    const attempt = attempts.current.get(botId);
    const shown = newest.current.get(botId);
    // Pressing Stop again answers the warning that the earlier one was not sent.
    unsentStop.current.delete(botId);
    if (attempt?.reconciling && (!shown || !activeTurn(shown))) {
      attempt.stop = true;
      update(botId, s => ({ ...s, error: new Error(pendingStopNotice), notice: pendingStopNotice }));
      return;
    }
    if (creating.current.has(botId)) {
      creating.current.set(botId, true);
      return;
    }
    const turn = newest.current.get(botId);
    if (turn && activeTurn(turn)) stopTurn(botId, turn.id);
  }, [stopTurn, update]);
  const history = useCallback((botId: string, messages: ChatMessage[]) => {
    if (loadedHistory.current.has(botId) || !mounted.current) return;
    loadedHistory.current.add(botId);
    update(botId, (s) => {
      const merged = mergeHistory(messages, s.messages, s.turnId);
      return { ...s, historyLoaded: true, messages: merged, ...contextForMessages(merged, s.replyContext, s.discoveredReply) };
    });
    // Another tab may have appended a reply while the first discovery was
    // in flight. Re-read after the transcript snapshot has arrived.
    if (messages.some(m => m.from === "bot" && !m.debugOnly) && discovered.current.delete(botId)) {
      void recover(botId, botId);
    }
  }, [recover, update]);
  // After New chat the server holds no transcript, so the room starts empty with nothing left to resume.
  const cleared = useCallback((botId: string) => update(botId, (s) => ({ ...empty, historyLoaded: true, draft: s.draft })), [update]);
  const answered = useCallback((botId: string, promptId: string, approve = true) => update(botId, (s) => ({ ...s, ask: acknowledgePrompt(s.ask, promptId, approve) })), [update]);
  const draft = useCallback((botId: string, value: string) => update(botId, (s) => ({ ...s, draft: value })), [update]);
  const aside = useCallback((botId: string, key: string, text: string) => update(botId, (s) => ({ ...s, asides: { ...s.asides, [key]: { text } } })), [update]);
  const attach = useCallback((botId: string, report?: ReportReference) => update(botId, (s) => ({ ...s, report })), [update]);
  const attached = JSON.stringify(Object.entries(sessions).flatMap(([id, { report }]) => report ? [[id, report]] : []));
  const reports = useMemo(() => ({ reports: Object.fromEntries(JSON.parse(attached) as [string, ReportReference][]), attach }), [attached, attach]);
  const waiting = JSON.stringify(Object.entries(sessions).flatMap(([id, { ask }]) => ask && (!ask.decision || ask.decision === "pending") ? [[id, ask]] : []));
  const asks = useMemo(() => Object.fromEntries((JSON.parse(waiting) as [string, ChatSession["ask"]][]).map(([id, ask]) => [id, { ask }])), [waiting]);
  return (
    <ChatContext value={{ sessions, send, resume, stop, recover, history, cleared, answered, draft, aside, viewing }}>
      <AskContext value={asks}><ReportContext value={reports}>{children}</ReportContext></AskContext>
    </ChatContext>
  );
}

/** Waiting questions only, so typing does not redraw the frame. */
export const useChatAsks = () => use(AskContext);
/** Each hob's report question stays with its draft. */
export const useChatReports = () => use(ReportContext);
export function useChatSessions() {
  const value = use(ChatContext);
  if (!value) throw new Error("ChatSessionsProvider is required");
  return value;
}
export function useBotChat(botId: string) {
  const value = useChatSessions();
  useEffect(() => { void value.recover(botId, botId); }, [botId, value.recover]);
  // A ref for the element that shows replies: only a rendered thread silences the reply toast.
  const showsReplies = useCallback((pane: HTMLElement | null) => pane ? value.viewing(botId) : undefined, [botId, value.viewing]);
  return { ...value, session: value.sessions[botId] ?? empty, showsReplies };
}
