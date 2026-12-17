import { createContext, useCallback, use, useEffect, useRef, useState, type ReactNode } from "react";
import { ApiError, api, botReply, type ChatTurn, type ContextUsage, type ReportReference, type TaskMessage, type ToolReceipt } from "../api";
import { useFeedback } from "./Motion";
import type { MessageFile } from "../uploads";
import { useUploadAcceptance } from "./Uploads";

export interface ChatMessage {
  kind: "said"; id: string; from: "me" | "bot"; text: string; at: number;
  durableTurnId?: string; debugOnly?: boolean;
  notice?: boolean; animate?: boolean; pending?: boolean; recovered?: boolean;
  tools?: string[]; attempts?: string[]; tokens?: number; cost?: number; sessionId?: string;
  transcript?: TaskMessage[]; receipts?: ToolReceipt[];
  files?: MessageFile[];
  /** The Hearth job a message was sent about. */
  job?: string;
}
interface ChatSession {
  messages: ChatMessage[]; historyLoaded: boolean; busy: boolean; working: boolean; draft: string;
  partial: string; liveReply: { id: string; at: number } | null; turnId: string | null;
  notice: string; error: Error | null; reconnecting: boolean;
  contextUsage?: ContextUsage;
  ask: { id: string; reason: string; action?: string; resource?: string } | null;
}
const empty: ChatSession = { messages: [], historyLoaded: false, busy: false, working: false, draft: "", partial: "", liveReply: null, turnId: null, notice: "", error: null, ask: null, reconnecting: false };

/** Keep local attachments and receipts, but display each durable message once. */
function mergeHistory(history: ChatMessage[], live: ChatMessage[], latest: string | null) {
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
  return [...merged, ...live.filter(m => !taken.has(m.id))];
}
const ChatContext = createContext<{
  sessions: Record<string, ChatSession>;
  send: (botId: string, text: string, name: string, uploadIDs?: string[], files?: MessageFile[], report?: ReportReference, job?: string) => Promise<void>;
  stop: (botId: string) => void;
  recover: (botId: string, name: string) => Promise<void>;
  history: (botId: string, messages: ChatMessage[]) => void;
  answered: (botId: string) => void;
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

/** The meter belongs to the reply on screen: only a new reply replaces it, even with nothing.
 * A stopped, failed or still-running turn leaves the previous reply, and its meter, in place. */
export function nextContextUsage(previous: ContextUsage | undefined, turn: Pick<ChatTurn, "state" | "event">, usage: ContextUsage | undefined) {
  return turn.state === "completed" && (turn.event === "reply" || turn.event === "final") ? usage : previous;
}

/** A discovered meter applies only if no turn was shown while discovery was in flight:
 * a newer reply, even one with no meter, has already set the meter it belongs with. */
export function discoveredContextUsage(current: ContextUsage | undefined, shownBefore: number, shownNow: number, discovered: ContextUsage | undefined) {
  return shownBefore === shownNow ? discovered ?? current : current;
}

/** Browser connections observe server-owned turns. Unmounting only stops polling. */
export function ChatSessionsProvider({ children }: { children: ReactNode }) {
  const [sessions, setSessions] = useState<Record<string, ChatSession>>({});
  const sessionsRef = useRef(sessions);
  sessionsRef.current = sessions;
  const watchers = useRef(new Map<string, AbortController>());
  const discovered = useRef(new Set<string>());
  // Turn states shown per conversation, so a slow discovery cannot overwrite newer state.
  const shown = useRef(new Map<string, number>());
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
    return () => {
      mounted.current = false;
      for (const controller of active.values()) controller.abort();
      active.clear();
    };
  }, []);

  const apply = useCallback((botId: string, turn: ChatTurn, recovered: boolean) => {
    const at = new Date(turn.created_at).getTime();
    const replyId = `reply-${turn.id}`;
    shown.current.set(botId, (shown.current.get(botId) ?? 0) + 1);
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
        messages = [...messages, { kind: "said", id: `message-${turn.id}`, from: "me", text: turn.message, at, recovered, animate: !recovered, files: turn.files, durableTurnId }];
      }
      if (durableTurnId) messages = messages.map(m => {
        if (m.id === `message-${turn.id}`) return { ...m, durableTurnId };
        if (m.from === "me" && m.durableTurnId === durableTurnId && turn.files?.some(f => f.preview_jpeg) && !m.files?.some(f => f.file || f.preview_jpeg)) return { ...m, files: turn.files };
        return m;
      });
      const active = turn.state === "running" || turn.state === "waiting";
      const common = { ...s, messages, turnId: turn.id, busy: active, working: active, reconnecting: false, error: null,
        liveReply: active ? { id: replyId, at: at + 1 } : null };
      if (turn.event === "needs_confirmation" && active) return { ...common, notice: "Your approval is needed to continue.", ask: {
        id: String(data.promptId ?? data.prompt_id ?? ""), reason: String(data.reason ?? ""), action: String(data.action ?? ""), resource: String(data.resource ?? ""),
      } };
      if (active) return { ...common, ask: null, partial: turn.event === "delta" ? String(data.text ?? "") : s.partial, notice: "Working on a reply. You can safely close this tab." };
      if (turn.event === "reply" || turn.event === "final") {
        const reply = botReply(data);
        const text = String(reply.text ?? data.reply ?? "");
        if (!text.trim()) return { ...common, ask: null, error: new Error("The node finished without a reply. Inspect the conversation before sending again.") };
        if (!messages.some((m) => m.id === replyId) && !recordedPair && !inTranscript("bot",text)) {
          messages = [...messages, { kind: "said", id: replyId, from: "bot", text, at: at + 1, recovered, animate: !recovered, durableTurnId,
            tools: reply.toolsUsed, attempts: reply.toolsAttempted, tokens: Number(reply.tokensUsed ?? 0), cost: Number(reply.costUsd ?? 0),
            sessionId: reply.sessionId, transcript: reply.transcript, receipts: reply.receipts }];
        }
        return { ...common, messages, contextUsage: nextContextUsage(s.contextUsage, turn, reply.contextUsage), partial: "", ask: null, notice: "Reply received." };
      }
      if (turn.event === "accepted") return { ...common, ask: null, notice: String(data.message ?? "Message joined an active turn."), messages: [...messages.filter((m) => m.id !== replyId), { kind: "said", id: replyId, from: "bot", text: String(data.message ?? "Message accepted."), at: at + 1, notice: true, debugOnly: true }] };
      return { ...common, ask: null, notice: "Reply interrupted.", error: new Error(String(data.message ?? "The reply was interrupted. Review the conversation before sending again.")) };
    });
  }, [update]);

  const watch = useCallback(async (botId: string, initial: ChatTurn, name: string, controller: AbortController, recovered: boolean) => {
    let turn = initial;
    let displayed = "";
    while (!controller.signal.aborted && mounted.current) {
      const version = `${turn.updated_at}:${turn.state}`;
      if (displayed !== version) {
        apply(botId, turn, recovered);
        displayed = version;
      }
      if (!["running", "waiting"].includes(turn.state)) {
        const onScreen = conversation.current === botId && document.visibilityState === "visible";
        if (!recovered && !onScreen) notify(turn.state === "completed" ? `${name} replied` : `${name}'s reply was interrupted`);
        window.dispatchEvent(new CustomEvent("lobslaw:chat-completed", { detail: botId }));
        break;
      }
      await pause(controller.signal);
      if (controller.signal.aborted) break;
      try {
        turn = await api.chatTurn(turn.id);
        update(botId, (s) => s.reconnecting ? { ...s, reconnecting: false } : s);
      }
      catch (error) {
        if (!mounted.current) break;
        if (error instanceof ApiError && [401, 403, 404].includes(error.status)) {
          update(botId, (s) => ({ ...s, busy: false, liveReply: null, error, reconnecting: false }));
          break;
        }
        update(botId, (s) => ({ ...s, reconnecting: true, notice: "Reconnecting… your reply continues on the server." }));
      }
    }
    if (watchers.current.get(botId) === controller) watchers.current.delete(botId);
  }, [apply, notify, update]);

  const recover = useCallback(async (botId: string, name: string) => {
    if (discovered.current.has(botId) || watchers.current.has(botId)) return;
    discovered.current.add(botId);
    try {
      const before = shown.current.get(botId) ?? 0;
      const { turn, reply_context_usage: usage } = await api.latestChatTurn(botId);
      // The newest reply's meter, which a later stopped or failed turn does not replace.
      const now = shown.current.get(botId) ?? 0;
      if (mounted.current) update(botId, (s) => ({ ...s, contextUsage: discoveredContextUsage(s.contextUsage, before, now, usage) }));
      if (!turn || !mounted.current || watchers.current.has(botId)) return;
      const controller = new AbortController();
      watchers.current.set(botId, controller);
      await watch(botId, turn, name, controller, true);
    } catch { discovered.current.delete(botId); }
  }, [watch]);

  const send = useCallback(async (botId: string, text: string, name: string, uploadIDs: string[] = [], files: MessageFile[] = [], report?: ReportReference, job?: string) => {
    if ((!text.trim() && !uploadIDs.length) || watchers.current.has(botId)) return;
    const controller = new AbortController();
    watchers.current.set(botId, controller);
    update(botId, (s) => ({ ...s, busy: true, working: true, error: null, notice: "Sending your message…" }));
    const id = requestID();
    try {
      // Retrying the same id recovers a lost creation response, never a second turn.
      let turn: ChatTurn;
      try { turn = await api.createChatTurn(id, botId, text, undefined, uploadIDs, report, job); }
      catch (error) {
        if (error instanceof ApiError && error.status === 409) {
          const latest = await api.latestChatTurn(botId);
          if (!latest.turn || !["running", "waiting"].includes(latest.turn.state)) throw error;
          await watch(botId, latest.turn, name, controller, true);
          return;
        }
        if (error instanceof ApiError) throw error;
        try { turn = await api.createChatTurn(id, botId, text, undefined, uploadIDs, report, job); }
        catch { turn = await api.chatTurn(id); }
      }
      if (!mounted.current) return;
      acceptUploads(botId ? `bot:${botId}` : "assistant", uploadIDs);
      update(botId, (s) => ({ ...s, draft: "", messages: [...s.messages, { kind: "said", id: `message-${turn.id}`, from: "me", text, at: Date.parse(turn.created_at), animate: true, files, job }] }));
      await watch(botId, turn, name, controller, false);
    } catch (error) {
      if (mounted.current) update(botId, (s) => ({ ...s, busy: false, liveReply: null, error: error as Error }));
    } finally {
      if (watchers.current.get(botId) === controller) watchers.current.delete(botId);
    }
  }, [update, watch, acceptUploads]);

  const stop = useCallback((botId: string) => {
    const id = sessionsRef.current[botId]?.turnId;
    if (!id) return;
    void api.stopChatTurn(id).then((turn) => apply(botId, turn, false)).catch((error: Error) => update(botId, (s) => ({ ...s, error })));
  }, [apply, update]);
  const history = useCallback((botId: string, messages: ChatMessage[]) => update(botId, (s) => {
    if (s.historyLoaded) return s;
    return { ...s, historyLoaded: true, messages: mergeHistory(messages, s.messages, s.turnId) };
  }), [update]);
  const answered = useCallback((botId: string) => update(botId, (s) => ({ ...s, ask: null })), [update]);
  const draft = useCallback((botId: string, value: string) => update(botId, (s) => ({ ...s, draft: value })), [update]);
  return (
    <ChatContext value={{ sessions, send, stop, recover, history, answered, draft, viewing }}>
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
