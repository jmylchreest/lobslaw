import { createContext, useCallback, use, useEffect, useRef, useState, type ReactNode } from "react";
import { ApiError, api, botReply, type ChatTurn, type ContextUsage, type ReportReference, type TaskMessage, type ToolReceipt } from "../api";
import { useFeedback } from "./Motion";
import type { MessageFile } from "../uploads";
import { useUploadAcceptance } from "./Uploads";

export interface ChatMessage {
  kind: "said"; id: string; from: "me" | "bot"; text: string; at: number;
  durableTurnId?: string; journalReplyId?: string; debugOnly?: boolean;
  notice?: boolean; animate?: boolean; pending?: boolean; recovered?: boolean;
  tools?: string[]; attempts?: string[]; tokens?: number; cost?: number; sessionId?: string;
  transcript?: TaskMessage[]; receipts?: ToolReceipt[];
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
  ask: { id: string; reason: string; action?: string; resource?: string } | null;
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
    return { ...match, files: match.files ?? m.files, durableTurnId: m.durableTurnId ?? match.durableTurnId };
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
  /** `keepDraft` leaves the composer alone, for a send that is not the composer's text. */
  send: (botId: string, text: string, name: string, uploadIDs?: string[], files?: MessageFile[], report?: ReportReference, job?: string, keepDraft?: boolean) => Promise<void>;
  /** Continues an interrupted turn from its saved checkpoint instead of resending the message. */
  resume: (botId: string, name: string) => Promise<void>;
  stop: (botId: string) => void;
  recover: (botId: string, name: string) => Promise<void>;
  history: (botId: string, messages: ChatMessage[]) => void;
  answered: (botId: string, promptId: string) => void;
  draft: (botId: string, value: string) => void;
  viewing: (botId: string) => () => void;
} | null>(null);

function requestID() {
  const bytes = new Uint8Array(16); crypto.getRandomValues(bytes);
  return `chat-${Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("")}`;
}
const pause = (signal: AbortSignal) => new Promise<void>((resolve) => {
  const done = () => { clearTimeout(timer); signal.removeEventListener("abort", done); resolve(); };
  const timer = window.setTimeout(done, 1200); signal.addEventListener("abort", done, { once: true });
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
// A resume that could not be confirmed is accepted once its turn shows a newer change.
const resumedSince = (turn: ChatTurn, after?: string) => !!after && precise(turn.updated_at) > precise(after);
// The gateway's own refusals of a resume; anything else, a proxy's 408 or 504 included, may hide a claim.
const resumeRefused = (error: unknown) => error instanceof ApiError && [400, 401, 403, 404, 409].includes(error.status);
// How long discovery automatically looks for an unconfirmed resume.
const RESUME_PENDING_MS = 120_000;
const activeTurn = (turn: Pick<ChatTurn, "state">) => turn.state === "running" || turn.state === "waiting";

export function supersededTurn(shown: TurnSnapshot | undefined, turn: TurnSnapshot) {
  if (!shown) return false;
  if (shown.id === turn.id) {
    // A resumed reply keeps its id, so an interrupted copy yields to a newer running one.
    const newer = !shown.updated_at || !turn.updated_at || precise(turn.updated_at) > precise(shown.updated_at);
    return !activeTurn(shown) && !(shown.state === "interrupted" && activeTurn(turn) && newer);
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

export function acknowledgePrompt(ask: ChatSession["ask"], promptId: string) {
  return ask?.id === promptId ? null : ask;
}

/** Browser connections observe server-owned turns. Unmounting only stops polling. */
export function ChatSessionsProvider({ children }: { children: ReactNode }) {
  const [sessions, setSessions] = useState<Record<string, ChatSession>>({});
  const watchers = useRef(new Map<string, AbortController>());
  const discovered = useRef(new Set<string>());
  const discovering = useRef(new Set<string>());
  const loadedHistory = useRef(new Set<string>());
  // Discovery that could not read the current attempt tries again, with backoff.
  const retries = useRef(new Map<string, { timer?: number; attempt: number }>());
  const recoverRef = useRef<(botId: string, name: string) => Promise<void>>(async () => {});
  const stopTurnRef = useRef<(botId: string, id: string) => void>(() => {});
  const newest = useRef(new Map<string, TurnSnapshot>());
  const creating = useRef(new Map<string, boolean>());
  // A resume whose outcome is unknown waits for discovery, with any Stop pressed meanwhile.
  const pendingResumes = useRef(new Map<string, { id: string; after?: string; stop: boolean; until: number; unchanged?: ChatTurn }>());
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
    return () => {
      mounted.current = false;
      for (const retry of pending.values()) window.clearTimeout(retry.timer);
      pending.clear();
      for (const controller of active.values()) controller.abort();
      active.clear();
    };
  }, []);

  const apply = useCallback((botId: string, turn: ChatTurn, recovered: boolean) => {
    const at = new Date(turn.created_at).getTime();
    const replyId = `reply-${turn.id}`;
    if (!mounted.current || supersededTurn(newest.current.get(botId), turn)) return false;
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
      const common = { ...s, messages, turnId: turn.id, busy: active, working: active, reconnecting: false, error: null, interrupted: false, resumable: false, ahead: null,
        partial: active && !newAttempt ? s.partial : "",
        liveReply: active ? { id: replyId, at: nextMessageTime(messages, at + 1) } : null };
      if (turn.event === "needs_confirmation" && active) return { ...common, notice: "Your approval is needed to continue.", ask: {
        id: String(data.promptId ?? data.prompt_id ?? ""), reason: String(data.reason ?? ""), action: String(data.action ?? ""), resource: String(data.resource ?? ""),
      } };
      if (active && turn.event === "queued") return { ...common, ask: null, ...queuePosition(data) };
      if (active) return { ...common, ask: null, partial: turn.event === "delta" ? String(data.text ?? "") : common.partial, notice: workingNotice };
      if (turn.event === "reply" || turn.event === "final") {
        const reply = botReply(data);
        const text = String(reply.text ?? data.reply ?? "");
        if (!text.trim()) return { ...common, ask: null, error: new Error("The node finished without a reply. Inspect the conversation before sending again.") };
        if (!messages.some((m) => m.id === replyId) && !recordedPair && !inTranscript("bot",text)) {
          messages = [...messages, { kind: "said", id: replyId, from: "bot", text, at: nextMessageTime(messages, at + 1), recovered, animate: !recovered, durableTurnId,
            tools: reply.toolsUsed, attempts: reply.toolsAttempted, tokens: Number(reply.tokensUsed ?? 0), cost: Number(reply.costUsd ?? 0),
            sessionId: reply.sessionId, transcript: reply.transcript, receipts: reply.receipts }];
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
  }, [update]);

  const watch = useCallback(async (botId: string, initial: ChatTurn, name: string, controller: AbortController, recovered: boolean) => {
    let turn = initial;
    let displayed = "";
    while (!controller.signal.aborted && mounted.current) {
      const version = `${turn.updated_at}:${turn.state}:${turn.event}:${turn.data?.promptId ?? turn.data?.prompt_id ?? ""}`;
      if (displayed !== version) {
        if (!apply(botId, turn, recovered)) break;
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
        turn = await api.chatTurn(turn.id);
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
  }, [apply, notify, update]);

  const restoreReply = useCallback((botId: string, latest: Awaited<ReturnType<typeof api.latestChatTurn>>) => {
    if (!latest.reply_turn_id) return;
    const discoveredReply = { id: latest.reply_turn_id, durableId: latest.reply_durable_turn_id, usage: latest.reply_context_usage ?? undefined };
    update(botId, (s) => ({ ...s, discoveredReply, ...contextForMessages(s.messages, s.replyContext, discoveredReply) }));
  }, [update]);

  // Keep the resume identity after retries expire so a later discovery can still reconcile it.
  const settleResume = useCallback((botId: string) => {
    const pending = pendingResumes.current.get(botId);
    if (!pending || Date.now() < pending.until) return false;
    discovered.current.delete(botId);
    window.clearTimeout(retries.current.get(botId)?.timer);
    retries.current.delete(botId);
    const turn = pending.unchanged;
    if (turn && newest.current.get(botId)?.id === turn.id && turn.checkpoint_available && !turn.checkpoint_uncertain) {
      update(botId, (s) => ({ ...s, interrupted: true, resumable: true }));
    }
    return true;
  }, [update]);

  const retryDiscovery = useCallback((botId: string, name: string, error: unknown) => {
    // Undiscovered either way, so reopening the conversation looks it up afresh.
    discovered.current.delete(botId);
    if (settleResume(botId)) return;
    if (!retryableDiscoveryError(error)) {
      window.clearTimeout(retries.current.get(botId)?.timer);
      retries.current.delete(botId);
      return;
    }
    const retry = retries.current.get(botId) ?? { attempt: 0 };
    if (retry.timer !== undefined || !mounted.current) return;
    const until = pendingResumes.current.get(botId)?.until;
    retry.timer = window.setTimeout(() => {
      retry.timer = undefined;
      if (mounted.current && !settleResume(botId)) void recoverRef.current(botId, name);
    }, Math.min(1200 * 2 ** retry.attempt, 30_000, until === undefined ? Infinity : Math.max(0, until - Date.now())));
    retry.attempt++;
    retries.current.set(botId, retry);
  }, [settleResume]);

  const recover = useCallback(async (botId: string, name: string) => {
    if (discovering.current.has(botId)) return;
    discovering.current.add(botId);
    try {
      let fallback: Awaited<ReturnType<typeof api.latestChatTurn>> | undefined;
      let refreshError: unknown;
      let refreshFailed = false;
      while (mounted.current && !discovered.current.has(botId) && !watchers.current.has(botId)) {
        discovered.current.add(botId);
        const latest = await api.latestChatTurn(botId).catch(error => {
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
        const pending = pendingResumes.current.get(botId);
        const claimed = !!pending && !!latest.turn && latest.turn.id === pending.id && resumedSince(latest.turn, pending.after);
        if (pending && !claimed && latest.turn?.id === pending.id && !watchers.current.has(botId)) {
          if (latest.turn.state === "interrupted" && latest.turn.updated_at === pending.after) pending.unchanged = latest.turn;
          // The claim may still land: keep looking, with backoff, rather than settling on the old copy.
          // After expiry only an explicit discovery reconciles it; older snapshots are still ignored.
          if (!settleResume(botId)) retryDiscovery(botId, name, new TypeError("resume outcome unknown"));
          break;
        }
        if (retries.current.get(botId)?.timer === undefined) retries.current.delete(botId);
        if (watchers.current.has(botId)) {
          // Send will refresh after releasing its watcher.
          discovered.current.delete(botId);
          break;
        }
        pendingResumes.current.delete(botId);
        // The newer snapshot replaces the cached interrupted copy, whatever its state.
        if (claimed) newest.current.delete(botId);
        if (!latest.turn || supersededTurn(newest.current.get(botId), latest.turn)) break;
        const controller = new AbortController();
        watchers.current.set(botId, controller);
        const watching = watch(botId, latest.turn, name, controller, true);
        // Honour an earlier Stop even after expiry: the user asked to stop this turn.
        if (claimed && pending?.stop && activeTurn(latest.turn)) stopTurnRef.current(botId, latest.turn.id);
        await watching;
      }
    } catch (error) { retryDiscovery(botId, name, error); }
    finally { discovering.current.delete(botId); }
  }, [restoreReply, retryDiscovery, settleResume, watch]);
  recoverRef.current = recover;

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
  stopTurnRef.current = stopTurn;

  const send = useCallback(async (botId: string, text: string, name: string, uploadIDs: string[] = [], files: MessageFile[] = [], report?: ReportReference, job?: string, keepDraft = false) => {
    if ((!text.trim() && !uploadIDs.length) || watchers.current.has(botId)) return;
    // A new message supersedes a resume still awaiting confirmation, and Stop now targets it.
    pendingResumes.current.delete(botId);
    const controller = new AbortController();
    watchers.current.set(botId, controller);
    creating.current.set(botId, false);
    update(botId, (s) => ({ ...s, turnId: null, busy: true, working: true, ask: null, error: null, interrupted: false, resumable: false, notice: "Sending your message…" }));
    const id = requestID();
    try {
      // Retrying the same id recovers a lost creation response, never a second turn.
      let turn: ChatTurn;
      try { turn = await api.createChatTurn(id, botId, text, undefined, uploadIDs, report, job); }
      catch (error) {
        if (error instanceof ApiError && error.status === 409) {
          const latest = await api.latestChatTurn(botId);
          restoreReply(botId, latest);
          creating.current.delete(botId);
          if (latest.turn && !supersededTurn(newest.current.get(botId), latest.turn)) {
            await watch(botId, latest.turn, name, controller, true);
            if (activeTurn(latest.turn)) return;
          }
          throw error;
        }
        if (error instanceof ApiError) throw error;
        try { turn = await api.createChatTurn(id, botId, text, undefined, uploadIDs, report, job); }
        catch { turn = await api.chatTurn(id); }
      }
      if (!mounted.current) return;
      const shouldStop = creating.current.get(botId);
      creating.current.delete(botId);
      acceptUploads(botId ? `bot:${botId}` : "assistant", uploadIDs);
      update(botId, (s) => ({ ...s, draft: keepDraft ? s.draft : "", messages: [...s.messages, { kind: "said", id: `message-${turn.id}`, from: "me", text, at: nextMessageTime(s.messages, Date.parse(turn.created_at)), animate: true, files, job }] }));
      const watching = watch(botId, turn, name, controller, false);
      if (shouldStop && activeTurn(turn)) stopTurn(botId, turn.id);
      await watching;
    } catch (error) {
      if (mounted.current) update(botId, (s) => ({ ...s, turnId: newest.current.get(botId)?.id ?? null, busy: false, working: false, liveReply: null, error: error as Error }));
    } finally {
      if (watchers.current.get(botId) === controller) {
        watchers.current.delete(botId);
        creating.current.delete(botId);
      }
      if (mounted.current) void recover(botId, name);
    }
  }, [update, watch, acceptUploads, recover, restoreReply, stopTurn]);

  const resume = useCallback(async (botId: string, name: string) => {
    if (watchers.current.has(botId)) return;
    const turn = newest.current.get(botId);
    if (!turn) return;
    // A new attempt retires the previous one's record, so its answer cannot be overridden by it.
    pendingResumes.current.delete(botId);
    const controller = new AbortController();
    watchers.current.set(botId, controller);
    // Stop pressed before the resume answers is remembered, as for a new message.
    creating.current.set(botId, false);
    update(botId, (s) => ({ ...s, busy: true, working: true, ask: null, error: null, resumable: false, notice: "Resuming your reply…" }));
    const follow = async (resumed: ChatTurn) => {
      const shouldStop = creating.current.get(botId);
      creating.current.delete(botId);
      // A resumed turn keeps its id: forget the interrupted copy so the watch adopts
      // any snapshot of it, terminal ones included, rather than treating it as superseded.
      newest.current.delete(botId);
      const watching = watch(botId, resumed, name, controller, false);
      if (shouldStop && activeTurn(resumed)) stopTurn(botId, resumed.id);
      await watching;
    };
    try {
      const resumed = await api.resumeChatTurn(turn.id);
      if (!mounted.current) return;
      await follow(resumed);
    } catch (error) {
      // Only the gateway's refusal is definite. Any other failure may hide a committed resume,
      // so read the turn back instead of retrying: a newer snapshot means it was claimed.
      const definite = resumeRefused(error);
      const committed = definite ? undefined : await api.chatTurn(turn.id).catch(() => undefined);
      if (!mounted.current) return;
      if (committed && resumedSince(committed, turn.updated_at)) await follow(committed);
      else {
        if (!definite) {
          // Still unknown: discovery keeps reading the turn, with backoff, and keeps any Stop.
          const unchanged = committed?.state === "interrupted" && committed.updated_at === turn.updated_at ? committed : undefined;
          pendingResumes.current.set(botId, { id: turn.id, after: turn.updated_at, stop: !!creating.current.get(botId), until: Date.now() + RESUME_PENDING_MS, unchanged });
          discovered.current.delete(botId);
        }
        update(botId, (s) => ({ ...s, busy: false, working: false, resumable: false, error: error as Error }));
      }
    } finally {
      if (watchers.current.get(botId) === controller) {
        watchers.current.delete(botId);
        creating.current.delete(botId);
      }
      if (mounted.current) void recover(botId, name);
    }
  }, [update, watch, recover, stopTurn]);

  const stop = useCallback((botId: string) => {
    if (creating.current.has(botId)) {
      creating.current.set(botId, true);
      return;
    }
    const pending = pendingResumes.current.get(botId);
    if (pending && !watchers.current.has(botId) && Date.now() < pending.until) {
      // Discovery applies it once the unconfirmed resume shows up.
      pending.stop = true;
      return;
    }
    const turn = newest.current.get(botId);
    if (turn && activeTurn(turn)) stopTurn(botId, turn.id);
  }, [stopTurn]);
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
  const answered = useCallback((botId: string, promptId: string) => update(botId, (s) => ({ ...s, ask: acknowledgePrompt(s.ask, promptId) })), [update]);
  const draft = useCallback((botId: string, value: string) => update(botId, (s) => ({ ...s, draft: value })), [update]);
  return (
    <ChatContext value={{ sessions, send, resume, stop, recover, history, answered, draft, viewing }}>
      {children}
    </ChatContext>
  );
}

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
