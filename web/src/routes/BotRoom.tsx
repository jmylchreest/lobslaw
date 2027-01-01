import { personName } from "../lib/personName";
import { useCallback, useEffect, useEffectEvent, useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { Link, useLocation, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { ApprovalPreview, approvalOutcome, type ApprovalAsk } from "../components/ApprovalPreview";
import { toolDisplayName } from "../toolNames";
import { oneLine, reveal, revealProse } from "../lib/hiddenText";
import { HELD_WHY, useHeldWhileNew } from "../lib/holdNew";
import { hasHiddenParts, HIDDEN_NOTICE } from "../lib/taskDecision";
import { api, ApiError, type Bot, type InboxItem, type ReportReference, type TaskApproval, type TranscriptMessage } from "../api";
import { InboxSummaryNotice } from "../components/InboxSummaryNotice";
import { TaskEvidence } from "../components/TaskEvidence";
import { Markdown } from "../components/Markdown";
import { Bubble, Initial, Message, MessageBody } from "../ui/message";
import { Mascot } from "../components/Mascot";
import { MultiSelect, toolOptions } from "../components/MultiSelect";
import { Err, Spinner, useAsyncAction, useLoad, when } from "../components/ui";
import { botVars } from "../theme";
import { CheckIcon, Chevron, Collapse, Disclosure, StateText, StatusMark, useFeedback, useNewItems } from "../components/Motion";
import { CONTINUE_INTERRUPTED, useBotChat, type ChatMessage } from "../components/ChatSessions";
import { Composer } from "../components/Composer";
import { toComposer } from "../features/chat-panel";
import { TranscriptText } from "../components/SourceContent";
import { MessageFiles } from "../components/Uploads";
import { legacyChatFiles, type MessageFile } from "../uploads";
import { agentExchanges, handoffProgress, isAgentNote, isAgentReply, isPeerItem, legacyAskReceipt } from "../lib/agentExchanges";
import { withoutLeadingRecall } from "../sourceBlocks";
import { Icon } from "../ui/icon";
import { LiveJobCard } from "../features/live-job-card";
import { liveJobsForRoom, type LiveJob, type LiveJobReport } from "../lib/liveJobs";
import type { Progress } from "../lib/model";
import { jobCommand } from "../lib/newJobDraft";
import { RoutineScheduleEditor } from "../features/routine-schedule-editor";
import { cadenceText } from "../lib/scheduleReceiptTime";
import { clock } from "../lib/presentation";
import { placeAt, placedLine, type Place } from "../lib/place";
import { everyTool } from "../lib/hobTools";
import { moveFocus } from "../lib/focus";

/** One bot, one room.
 *
 * Clicking a bot opens the CONVERSATION, not a settings form. That is
 * the whole shape of the change: the previous version made a bot
 * something you configure, with talking to it behind a separate page,
 * and the sidebar previews made that split read as a mistake.
 *
 * Its queue is woven into the same thread rather than living on a tab.
 * A bot that answered you at 14:02 and worked a scheduled task at
 * 14:05 did those things in one timeline, and splitting them across
 * two views makes you reconstruct the order by hand.
 */

const bottomThreshold = 80;

type Entry =
  | ChatMessage
  | { kind: "work"; item: InboxItem; at: number }
  | { kind: "sent"; item: InboxItem; at: number }
  | { kind: "exchange"; item: InboxItem; reply?: InboxItem; at: number }
  | { kind: "live-job"; job: LiveJob; title: string; at: number }
  | { kind: "posted"; id: string; at: number; node: ReactNode };

type RoomPortrait = (id: string, size: number, state?: "working" | "waiting") => ReactNode;
/** Where a reader had scrolled to in each conversation. */
const places = new Map<string, Place>();
const lines = (pane: Element) => [...pane.querySelectorAll(".thread-in :is(.msg, p, li, pre, tr, h1, h2, h3, h4)")].map(el => {
  const { messageId, workId, jobId, request } = el.closest<HTMLElement>("[data-message-id], [data-work-id], [data-job-id], [data-request]")?.dataset ?? {};
  return { el, entry: messageId ?? workId ?? jobId ?? request, text: el.textContent };
});

export interface ConversationPresentation {
  /** Panel and full page share scroll position by this name. */
  place?: string;
  portrait: RoomPortrait;
  /** Beside a page: the panel has its own heading, without settings. */
  panel?: boolean;
  publications: { id: string; at: number; node: ReactNode; turn?: string }[];
  role?: string;
  example?: string;
  main?: boolean;
  demo?: boolean;
  /** Opens New job, with any text asked for after /job. */
  onNewJob?: (text?: string) => void;
  debug?: boolean;
  report?: { reference: ReportReference; label: ReactNode };
  taskRecords?: TaskApproval[];
  /** Progress entries come newest first; now is the server's clock, for their ages. */
  liveJobs?: { bots: string[]; reports: LiveJobReport[]; progress?: Progress[] | null; now?: number };
  /** Shown first among the header actions, for example the decisions waiting on the reader. */
  headerActions?: ReactNode;
  /** Where the header actions render instead of the room head, as on phones; the name row is then for screen readers only. */
  actionsSlot?: HTMLElement | null;
  /** Chips above the composer that put their text in the box; the send stays with the reader. */
  /** Shown under the greeting; firstOnly ones go once the chat has begun, the rest move above the message box. */
  suggestions?: { label: string; text: string; firstOnly?: boolean }[];
  /** The reader's display name, shown beside what they said. */
  you?: string;
  /** The reader’s principal, used only to resolve their name. */
  user?: string;
  /** Requests this hob is waiting on, shown at the foot of its thread. */
  pending?: ReactNode;
}

// Shortcuts under the composer. Sending "/job" with or without text also opens New job; chat itself parses no commands.
export const composerCommands = [
  { label: "/job", name: "New job", to: undefined },
  { label: "/schedule", name: "New schedule", to: "/schedules/new" },
];
function dayLabel(at: number) {
  const day = new Date(at), today = new Date();
  if (day.toDateString() === today.toDateString()) return "Today";
  const yesterday = new Date(today);
  yesterday.setDate(today.getDate() - 1);
  return day.toDateString() === yesterday.toDateString() ? "Yesterday" : day.toLocaleDateString([], { weekday: "long", day: "numeric", month: "long" });
}

/** Loads a hob's stored conversation into its chat session once, so a thread shows what was said before this visit. */
export function useStoredConversation(botId: string, history: (botId: string, messages: ChatMessage[]) => void) {
  useEffect(() => {
    let live = true;
    // The console files a bot's own conversation under bot:<id>, the address the turn runner writes to.
    const id = `bot:${botId}`;
    Promise.all([api.transcript(id, true), api.botSessions(botId)])
      .then(([msgs, sessions]) => {
        if (!live) return;
        // Stored messages have no timestamp, so they are spaced back from the session's last write; sequence still decides their order.
        const anchor = sessions.find((x) => x.id === id)?.updated_at;
        const end = anchor ? new Date(anchor).getTime() : Date.now();
        const entries = msgs.map(toEntry).filter((e): e is ChatMessage => e !== null);
        const spacing = 30_000;
        entries.forEach((e, i) => { e.at = end - (entries.length - 1 - i) * spacing; });
        history(botId, entries);
      })
      // A bot nobody has spoken to yet has no transcript, so a 404 is not a failure worth showing.
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [botId, history]);
}

export function BotRoom({ onChanged, conversationId, presentation }: { onChanged: () => void; conversationId?: string; presentation?: ConversationPresentation }) {
  const { botId: routeId = "" } = useParams();
  const botId = conversationId ?? routeId;
  const { data: bot, error, loading, reload } = useLoad(() => api.getBot(botId), [botId]);
  const { data: work, reload: reloadWork } = useLoad(() => api.listInbox(botId, "all"), [botId]);
  // What this bot HANDED OUT. A bot's own inbox is only half the
  // story: the coordinator delegating the launch to marketing wrote a
  // row in marketing's queue and nothing in its own, so the delegation
  // was invisible in the one room where you were watching it happen.
  // The activity feed is the only cross-bot view, so the outgoing side
  // is filtered out of it.
  const { data: feed, reload: reloadFeed } = useLoad(() => api.activity(200), [botId]);
  // For names. "handed to marketing" is a record; "handed to
  // Marketing" is a sentence about a colleague, and the whole point of
  // this screen is that these read as people.
  const { data: roster } = useLoad(() => api.listBots(), []);
  const { session, send: sendMessage, resume: resumeTurn, stop, history, cleared, answered, draft: saveDraft, showsReplies } = useBotChat(botId);
  const { messages: said, draft, busy, working, partial, notice, error: sendErr, ask, liveReply, reconnecting, ahead, interrupted, resumable } = session;
  const setDraft = (value: string) => saveDraft(botId, value);
  // The company view's "Ask for a briefing" arrives as a query
  // parameter rather than a sent message: it drops the words in the
  // box and leaves the send to you. An action that fires a turn on
  // navigation is one you cannot change your mind about, and this is
  // the manager's question — you should get to word it.
  const [params, setParams] = useSearchParams();
  const location = useLocation();
  const navigate = useNavigate();
  const firstTask = location.state?.firstTask;
  const selectedWork = params.get("work");
  useEffect(() => {
    if (params.get("brief") === "1") {
      setDraft("Brief me. What is the team working on, what landed since I last asked, and what needs a decision from me?");
    }
  }, [params]);
  // When the draft was dropped in for you (Ask Bracken, a new hob's starter), the Composer holds off Enter-to-send briefly.
  const [seededAt, setSeededAt] = useState<number>();
  useEffect(() => {
    if (!presentation || typeof firstTask !== "string") return;
    if (!draft.trim()) {
      setDraft(firstTask);
      setSeededAt(Date.now());
    }
    // Offered once, so going back never brings the words again.
    navigate(location, { replace: true, state: { ...location.state, firstTask: undefined } });
  }, [botId, firstTask, location.key]);
  const [settings, setSettings] = useState(false);
  const [memories, setMemories] = useState(false);
  const [visitedSettings, setVisitedSettings] = useState(false);
  const room = useRef<HTMLDivElement>(null);
  const notify = useFeedback();
  const arrivals = useNewItems(work, botId);
  const threadPane = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  const place = presentation?.place;
  const kept = useRef(place ? places.get(place) : undefined);
  const lastScrollTop = useRef(0);
  const focusedWork = useRef<string | null>(null);
  const holdWork = useRef(false);
  useEffect(() => {
    follow.current = !kept.current;
    lastScrollTop.current = threadPane.current?.scrollTop ?? 0;
  }, [botId]);

  // A new bot is a new room. Carrying the spoken lines across would
  // show a conversation the bot you just opened has never had.
  //
  // Then load the one it HAS had. The thread is durable — the turn
  // runner writes it and reads it back, so the bot remembers too —
  // and not showing it made a refresh look like the conversation had
  // been thrown away.
  const asksSettings = params.has("settings") && !presentation?.demo;
  const visitedFor = useRef(botId);
  useEffect(() => {
    const same = visitedFor.current === botId;
    visitedFor.current = botId;
    setSettings(asksSettings);
    setVisitedSettings(seen => asksSettings || (same && seen));
  }, [botId, asksSettings]);
  useStoredConversation(botId, history);

  // The queue moves without you. Polling keeps the thread honest
  // rather than frozen at whatever it was when you arrived.
  const interval = presentation ? 2_500 : 8_000;
  useEffect(() => {
    const t = setInterval(() => { if (!document.hidden) { reloadWork(); reloadFeed(); } }, interval);
    const completed = (event: Event) => { if ((event as CustomEvent<string>).detail === botId) { reloadWork(); reloadFeed(); } };
    window.addEventListener("lobslaw:chat-completed", completed);
    return () => { clearInterval(t); window.removeEventListener("lobslaw:chat-completed", completed); };
  }, [botId, reloadWork, reloadFeed, interval]);

  // `ask` belongs in here: a confirmation can arrive taller than the
  // space left and land with its buttons below the fold, so the one
  // message that REQUIRES an action was the one you could not see.
  // Settings replace the conversation in the same pane, so replies aren't on screen then.
  const showThread = useCallback((pane: HTMLDivElement | null) => {
    threadPane.current = pane;
    const hide = settings || memories ? undefined : showsReplies(pane);
    return () => { threadPane.current = null; hide?.(); };
  }, [settings, memories, showsReplies]);
  const pin = useEffectEvent(() => {
    const pane = threadPane.current;
    if (!pane || settings || memories) return;
    // Until the reader scrolls, a linked step stays in view while earlier messages land above it.
    if (!ask && holdWork.current && selectedWork && focusedWork.current === selectedWork) {
      pane.querySelector(`[data-work-id="${CSS.escape(selectedWork)}"]`)?.scrollIntoView({ block: "center" });
      lastScrollTop.current = pane.scrollTop;
      return;
    }
    if (!ask && kept.current && !selectedWork) {
      const line = placedLine(lines(pane), kept.current)?.el;
      if (line) pane.scrollTop += line.getBoundingClientRect().top - pane.getBoundingClientRect().top - kept.current.offset;
      lastScrollTop.current = pane.scrollTop;
      return;
    }
    if (!follow.current && !ask || selectedWork && focusedWork.current !== selectedWork) return;
    // Instant, because smooth scrolls lag behind text that is still streaming in.
    pane.scrollTo({ top: pane.scrollHeight, behavior: "instant" });
    // So scrolling up before the next frame still counts.
    if (follow.current) lastScrollTop.current = pane.scrollTop;
  });
  // Re-pin whenever the thread's content changes.
  useLayoutEffect(() => pin(), [said, work, feed, working, partial, ask, settings, memories, selectedWork]);
  // The thread only mounts once the bot has loaded.
  const threadMounted = bot != null;
  useLayoutEffect(() => {
    const pane = threadPane.current;
    const content = pane?.querySelector(".thread-in");
    if (!pane || !content) return;
    // Late layout (images, cards expanding) grows the thread without a render.
    const observer = new ResizeObserver(() => pin());
    observer.observe(content);
    observer.observe(pane);
    return () => {
      observer.disconnect();
      if (!place || kept.current || !pane.isConnected) return;
      const top = pane.getBoundingClientRect().top, all = lines(pane), tops = all.map(({ el }) => el.getBoundingClientRect().top - top);
      const line = tops.findIndex(offset => offset >= 0);
      if (follow.current || line < 0) places.delete(place);
      else places.set(place, placeAt(all, line, tops[line]));
    };
  }, [threadMounted]);
  useEffect(() => {
    if (!selectedWork) { focusedWork.current = null; holdWork.current = false; return; }
    if (settings || memories || focusedWork.current === selectedWork) return;
    const target = threadPane.current?.querySelector(`[data-work-id="${CSS.escape(selectedWork)}"]`);
    if (!target) return;
    focusedWork.current = selectedWork;
    follow.current = false;
    holdWork.current = true;
    // A job's steps sit in its closed Job details; open it so the step can be shown.
    const disclosure = target.closest("details");
    if (disclosure) disclosure.open = true;
    target.scrollIntoView({ block: "center" });
    // This scroll is ours, so landing near the bottom must not turn following back on before Job details grows.
    if (threadPane.current) lastScrollTop.current = threadPane.current.scrollTop;
  }, [selectedWork, settings, memories, work, feed]);
  useEffect(() => {
    if (settings || memories) threadPane.current?.scrollTo({ top: 0, behavior: "auto" });
  }, [settings, memories]);
  const startNewChat = async () => {
    try {
      await api.resetBotChat(botId);
      cleared(botId);
      notify(`Started a new chat with ${bot?.display_name || botId}`);
    } catch (e) {
      notify(e instanceof ApiError && e.status === 409 ? "Wait for the reply to finish, then start a new chat" : "Could not start a new chat");
    }
  };

  const send = (ids: string[] = [], files: MessageFile[] = []) => {
    if (!ids.length && draft.trim() === "/new") {
      if (busy) return void notify("Wait for the reply to finish, then start a new chat");
      void startNewChat();
      setDraft("");
      return;
    }
    const job = presentation?.onNewJob && !ids.length ? jobCommand(draft) : undefined;
    if (job === undefined) return void sendMessage(botId, draft.trim(), bot?.display_name || botId, ids, files, presentation?.report?.reference);
    presentation!.onNewJob!(job);
    setDraft("");
  };

  if (error) return <div className="wrap"><Err error={error} /></div>;
  if (loading && !bot) return <Spinner />;
  if (!bot) return null;

  // One timeline. Queue items and spoken lines interleave by time,
  // because that is the order they happened in.
  // Self-created tasks already appear in this bot's work queue.
  const sentByMe = (feed ?? []).filter((i) => i.sender === `bot:${bot.id}` && i.recipient !== bot.id);
  const names = new Map((roster ?? []).map((b) => [b.id, b.display_name || b.id]));
  const name = bot.display_name || bot.id;
  const portrait = presentation?.portrait;
  const sample = presentation?.example;
  const turnTimes = new Map<string, number>();
  for (const message of said) {
    if (message.durableTurnId && !message.debugOnly) turnTimes.set(message.durableTurnId, Math.max(turnTimes.get(message.durableTurnId) ?? 0, message.at));
  }
  // A suggestion already sent in this conversation isn't offered again.
  const suggestions = (presentation?.suggestions ?? []).filter(({ text }) => !said.some(message => message.from === "me" && message.text.trim() === text.trim()));
  const live = presentation?.liveJobs;
  const taskRecords = presentation?.taskRecords ?? [];
  const tasks = new Map(taskRecords.map(task => [task.id, task]));
  const grouped = live && liveJobsForRoom(bot.id, live.bots, work ?? [], feed ?? [], taskRecords);
  const exchanges = presentation ? agentExchanges(bot.id, work ?? [], feed ?? []).filter(({ item }) => !grouped?.covers(item)) : [];
  const requests = new Map(said.filter(m => m.from === "me" && m.durableTurnId).map(m => [m.durableTurnId, m]));
  const thread: Entry[] = [
    ...(work ?? []).filter(item => (!presentation || !isPeerItem(item)) && !grouped?.covers(item)).map((item) => ({
      kind: "work" as const, item,
      at: new Date(item.completed_at ?? item.created_at ?? 0).getTime(),
    })),
    ...(presentation ? [] : sentByMe).map((item) => ({
      kind: "sent" as const, item,
      at: new Date(item.created_at ?? 0).getTime(),
    })),
    ...exchanges.map(({ item, reply }) => ({ kind: "exchange" as const, item, reply, at: new Date(item.created_at ?? item.completed_at ?? 0).getTime() })),
    ...(grouped?.jobs ?? []).map(job => {
      const request = requests.get(job.id);
      const title = request?.text.replace(/^\/task\b\s*/, "").replace(/\s+/g, " ").trim() || "Work from this conversation";
      return { kind: "live-job" as const, job, title, at: request ? request.at + 0.5 : job.at };
    }),
    ...said.filter(e => !presentation || presentation.debug || !e.debugOnly),
    ...(presentation?.publications ?? []).map(item => ({ ...item, at: item.turn && turnTimes.has(item.turn) ? turnTimes.get(item.turn)! + 0.5 : item.at, kind: "posted" as const })),
    ...(busy && !ask && liveReply && !said.some((e) => e.kind === "said" && e.id === liveReply.id) ? [{
      kind: "said" as const, id: liveReply.id, from: "bot" as const, text: partial,
      at: liveReply.at, animate: true, pending: true,
    }] : []),
  ].sort((a, b) => a.at - b.at);
  const opening = thread.length === 0 && !working && !presentation?.pending;
  // Starters sit under the greeting while the chat is empty, then above the message box. A click fills the box and sends nothing.
  const shown = opening ? suggestions : suggestions.filter(suggestion => !suggestion.firstOnly);
  const starters = !!shown.length && <div className="hb-suggestions" role="group" aria-label="Suggestions">
    {shown.map(({ label, text }) => <button key={label} type="button" className="hb-chip" onClick={() => {
      setDraft(text);
      room.current?.querySelector<HTMLTextAreaElement>(".composer textarea")?.focus();
    }}>{label}</button>)}
  </div>;
  // A day line goes before the first dated entry of each day; history read back without times has none.
  let lastDay = "";
  const dayStarts = new Set(thread.filter(e => {
    if (e.at <= 1) return false;
    const day = new Date(e.at).toDateString();
    if (day === lastDay) return false;
    lastDay = day;
    return true;
  }));

  const actions = <div className="room-actions">
    {presentation?.headerActions}
    {!presentation?.demo && <button className={presentation ? "hb-btn hb-head-btn" : "btn ghost sm"} title="Start a new conversation with this hob. This clears your conversation with it, including its history." disabled={busy} onClick={() => { void startNewChat(); }}>
      New chat
    </button>}
    {!presentation?.demo && <button className={presentation ? "hb-btn hb-head-btn" : "btn ghost sm"} aria-expanded={settings} aria-controls="bot-settings" onClick={() => {
      setSettings((v) => !v);
      setMemories(false);
      setVisitedSettings(true);
      if (settings && params.has("settings")) setParams(now => { now.delete("settings"); return now; }, { replace: true, state: { ...location.state, firstTask: undefined } });
    }}>
      {settings ? "Close" : "Settings"}
    </button>}
  </div>;
  return (
    <div ref={room} className={`chat${presentation ? " hb-room" : ""}`} style={presentation ? undefined : botVars(bot.id)}>
      {!presentation?.panel && <header className={`room-head${presentation?.actionsSlot ? " sr-only" : ""}`}>
        {portrait?.(bot.id, 24, ask ? "waiting" : busy || (work ?? []).some(item => item.status === "claimed") ? "working" : undefined) ?? <Mascot id={bot.id} size={30} dim={!bot.enabled} working={busy || (work ?? []).some((item) => item.status === "claimed")} />}
        <div className="grow">
          <div className="room-nm">
            {presentation ? <h1 tabIndex={-1}>{name}</h1> : name}
            {bot.is_coordinator && !presentation && <span className="tag brand">coordinator</span>}
            {!bot.enabled && <span className="tag warn">disabled</span>}
          </div>
          {presentation ? <div className="meta">{[bot.is_coordinator ? presentation.role : bot.description, presentation.demo && "Scripted preview · no model connected"].filter(Boolean).join(" · ")}</div>
            : <div className="meta">{bot.description || `bot:${bot.id}`}</div>}
        </div>
        {(slot => slot ? createPortal(actions, slot) : actions)(presentation?.actionsSlot)}
      </header>}
      {!presentation?.demo && <div className="row"><button className="btn ghost sm" aria-expanded={memories} aria-controls="bot-memory" onClick={() => { setMemories(v => !v); setSettings(false); }}>What it remembers</button></div>}

      {/* What a screen reader is told, and the only thing on this
          screen that is live.

          Not the thread itself: `partial` grows a token at a time, and
          a live transcript would read every prefix of the reply aloud.
          So the region carries ONE short sentence per event — replied,
          needs approval, failed — and the reply itself stays in the
          thread to be read at the user's pace. */}
      <div className="sr-only" role="status" aria-live="polite">{notice}</div>
      {reconnecting && <div className="chat-reconnecting" role="status">Reconnecting… your reply is still running on the server.</div>}

      <div ref={showThread} className="thread" tabIndex={0} aria-label={memories ? "Remembered facts" : settings ? "Bot settings" : "Conversation"} onScroll={event => {
        // Only the reader scrolls up; our own pinning and growing content never do.
        const el = event.currentTarget;
        if (el.scrollTop === lastScrollTop.current) return;
        holdWork.current = false;
        if (kept.current) follow.current = false;
        kept.current = undefined;
        if (el.scrollHeight - el.clientHeight - el.scrollTop < bottomThreshold) follow.current = true;
        else if (el.scrollTop < lastScrollTop.current) follow.current = false;
        lastScrollTop.current = el.scrollTop;
      }}>
        <div className="thread-in" onClickCapture={event => {
            // Opening a disclosure means reading it, so following would scroll past its start.
            const details = event.target instanceof Element ? event.target.closest("summary")?.parentElement : null;
            if (details instanceof HTMLDetailsElement && !details.open) follow.current = false;
          }}>
          <Collapse open={memories} id="bot-memory">
            {memories && <Knows botId={bot.id} />}
          </Collapse>
          <Collapse open={settings} id="bot-settings">
            {visitedSettings && <div className="col gap-lg" key={bot.id}>
              <Settings bot={bot} focus={asksSettings} onConflict={reload} onSaved={() => { reload(); onChanged(); notify("Bot settings saved"); }} />
              <Routines botId={bot.id} active={settings} controls={!!presentation} />
            </div>}
          </Collapse>
          <Collapse open={!settings && !memories}>
            <div className="col gap-lg">
              {(!presentation || presentation.debug) && <BotHistory key={bot.id} botId={bot.id} />}
              {opening && (
                <div className="opening">
                  {portrait?.(bot.id, 78) ?? <Mascot id={bot.id} size={56} />}
                  <div className="nm">{presentation?.main ? `What's on the bench today?` : name}</div>
                  <div className="desc">{sample ? "Load the workshop example to see how the team hands off work. No model is connected, so replies are scripted." : presentation?.main ? `Tell ${name} what you need. Your chief of staff can work with the other hobs and bring their findings back here.` : bot.description || "Ask it something."}</div>
                  {!draft.trim() && starters}
                </div>
              )}
              {/* One flat keyed list, so an entry gaining or losing its day line keeps its element and state. */}
              {thread.flatMap((e) => {
                const divider = presentation && dayStarts.has(e) ? <div className="hb-day" key={`day-${e.at}`}><span>{dayLabel(e.at)}</span></div> : null;
                const entry = e.kind === "said" ? <Said key={e.id} e={e} bot={bot} portrait={portrait} debug={!presentation || !!presentation.debug} you={presentation ? presentation.you || "You" : undefined} />
                : e.kind === "live-job" ? <LiveJobCard key={`job-${e.job.id}`} job={e.job} title={e.title} names={names} portrait={portrait} demo={presentation?.demo}
                    reports={live?.reports.filter(report => report.turn === e.job.id) ?? []} progress={live?.progress} now={live?.now} onChanged={() => { reloadWork(); reloadFeed(); }} />
                : e.kind === "posted" ? <div className="hb-publication" key={e.id} data-message-id={e.id}>{e.node}</div>
                : e.kind === "sent" ? <Handoff key={`s-${e.item.id}`} item={e.item} names={names} />
                : e.kind === "exchange" ? <AgentExchangeCard key={`x-${e.item.id}`} item={e.item} reply={e.reply} viewer={bot.id} names={names} portrait={portrait} task={tasks.get(e.item.task_id || e.reply?.task_id || "")} />
                : <Work key={e.item.id} item={e.item} botId={bot.id} onChanged={reloadWork} arrived={arrivals.has(e.item.id)} presentation={presentation} names={names} />;
                return divider ? [divider, entry] : [entry];
              })}
              {presentation?.pending}
              {ask && <Approval key={ask.id} ask={ask} quiet={presentation?.panel} onAnswered={approve => answered(botId, ask.id, approve)} />}
              {sendErr && <div className="chat-error" role="alert"><Err error={sendErr} />{interrupted && !busy && resumable && <button className="btn sm" onClick={() => { toComposer(room.current); void resumeTurn(botId, name); }}>Resume</button>}{interrupted && !busy && !resumable && <button className="btn sm" onClick={() => { toComposer(room.current); void sendMessage(botId, CONTINUE_INTERRUPTED, name, [], [], undefined, undefined, true); }}>Continue</button>}<button className="btn ghost sm" onClick={() => {
                const last = [...said].reverse().find((message) => message.from === "me");
                if (last) setDraft(last.text);
              }}>Use last message again</button></div>}
            </div>
          </Collapse>
        </div>
      </div>

      <Collapse open={!settings && !memories} className="composer-reveal">
        {!opening && !busy && !draft.trim() && starters}
        {/* The queue position is a status, so the live region above already reads it out; this line is for the eye. */}
        {busy && ahead !== null && <div className="queue-line">Waiting for the model · {ahead} ahead of you</div>}
        <Composer conversation={`bot:${botId}`} draft={draft} seededAt={seededAt} onChange={setDraft} onSend={(...args) => {
          // Send turns into Stop, so a pressed button hands focus back.
          if (document.activeElement?.matches(".composer-send")) toComposer(room.current);
          follow.current = true;
          kept.current = undefined;
          send(...args);
        }} busy={busy} onStop={() => { toComposer(room.current); stop(botId); }} context={presentation?.report?.label} contextUsage={session.contextUsage} placeholder={presentation?.report ? `Ask ${name} about this report…` : `Message ${name}…`}
          docked={presentation ? composerCommands.map(({ label, name, to }) => <button key={label} type="button" className="hb-command" aria-label={name} onClick={() => to ? navigate(to) : presentation.onNewJob?.()}>{label}</button>) : undefined} />
      </Collapse>
    </div>
  );
}

/** A question the turn is blocked on, with the two answers.
 *
 * The console used to print "approve it on the channel you normally
 * use" — which was true only because this channel could not ask. It
 * can now: the turn is held open on the stream while you decide, so
 * answering here is what releases it.
 */
export function Approval({
  ask,
  onAnswered,
  quiet,
}: {
  ask: ApprovalAsk;
  onAnswered: (approve: boolean) => void;
  /** Beside a page: takes focus only from its own chat. */
  quiet?: boolean;
}) {
  const group = useRef<HTMLDivElement>(null);
  const { pending, run } = useAsyncAction();
  const [decision, setDecision] = useState(ask.decision);
  const answered = !!decision && decision !== "pending";
  const busy = pending || answered;
  const [error, setError] = useState<Error | null>(null);
  const { fresh, guard, box } = useHeldWhileNew(JSON.stringify(ask));
  const reason = revealProse(ask.reason);
  const label = ask.preview ? `${ask.preview.label} ${ask.preview.target}` : ask.reason;

  // Arriving never takes focus from typing, or puts it on an answer.
  useEffect(() => {
    const typing = group.current?.closest(".chat")?.querySelector<HTMLTextAreaElement>(".composer textarea")?.value;
    if (!answered && !quiet && !typing) moveFocus(null, group.current, {});
  }, [ask.id]);

  function answer(approve: boolean) {
    if (answered || pending) return;
    setError(null);
    // The buttons switch off, so the question holds focus meanwhile.
    group.current?.focus();
    run(async () => {
      try {
        await api.resolvePrompt(ask.id, approve);
        setDecision(approve ? "approved" : "denied");
        // Only if still here and nothing else has taken focus.
        const box = group.current;
        if (box && (document.activeElement === document.body || box.contains(document.activeElement))) toComposer(box);
        onAnswered(approve);
      } catch (e) {
        setError(e as Error);
        setDecision(undefined);
      }
    });
  }

  return (
    // role="group" with aria-labelledby, not role="dialog": this is
    // inline in the thread rather than modal, and claiming to be a
    // dialog would promise a focus trap and an Escape-to-dismiss that
    // do not exist — and should not, because dismissing the question
    // is not the same as answering it.
    <div ref={group} tabIndex={-1} className="ask" role="group" aria-labelledby={`ask-${ask.id}-title`} aria-describedby={`ask-${ask.id}-reason`}>
      {/* Announced the moment it arrives, for anyone not watching. */}
      <div className="ask-hd" role="status" id={`ask-${ask.id}-title`}>
        {approvalOutcome(decision)}
      </div>
      {!answered && <span className="sr-only" role="status">{`Needs your approval: ${oneLine(label, revealProse)}`}</span>}
      <div className="ask-reason" id={`ask-${ask.id}-reason`}>
        {ask.preview ? <ApprovalPreview preview={ask.preview} /> : reason}
      </div>
      {!ask.preview && ask.resource && (
        // The exact operation, verbatim and monospaced. An approval
        // dialog that paraphrases what it is asking about is how you
        // end up approving something else.
        <pre className="ask-what">
          {ask.action && ask.action !== "tool:exposed_turn" ? `${oneLine(ask.action)}: ` : ""}
          {ask.action === "tool:exposed_turn" ? toolDisplayName(ask.resource) : reveal(ask.resource)}
        </pre>
      )}
      {hasHiddenParts(ask) && <p className="ask-reason">{HIDDEN_NOTICE}</p>}
      {error && <Err error={error} />}
      <span id={`ask-${ask.id}-held`} className="sr-only">{fresh ? HELD_WHY : ""}</span>
      {!answered && <div ref={box} className="ask-btns">
        <button
          data-no-autofocus
          aria-disabled={fresh || undefined}
          aria-describedby={`ask-${ask.id}-held`}
          className="btn primary sm"
          onClick={guard(() => answer(true))}
          disabled={busy}
          aria-label={`Approve: ${oneLine(label, revealProse)}`}
        >
          {busy ? "…" : "Approve"}
        </button>
        <button
          data-no-autofocus
          aria-disabled={fresh || undefined}
          aria-describedby={`ask-${ask.id}-held`}
          className="btn ghost sm"
          onClick={guard(() => answer(false))}
          disabled={busy}
          aria-label={`Deny: ${oneLine(label, revealProse)}`}
        >
          Deny
        </button>
      </div>}
    </div>
  );
}

/** One stored message as a thread entry.
 *
 * Internal roles such as tool, system, checkpoint, and continuation are
 * omitted from the chat thread. An assistant
 * message with no text is a tool-call step, which has nothing to show.
 */
function toEntry(m: TranscriptMessage): Entry | null {
  if (m.role !== "user" && m.role !== "assistant") return null;
  const content = m.content ?? "";
  const display = m.role !== "user" ? { text: content } : m.files ? { text: content, files: m.files } : legacyChatFiles(withoutLeadingRecall(content));
  const text = display.text.trim();
  if (!text && !display.files?.length) return null;
  // `at` is filled in by the caller, which knows when the session was
  // last written; a sequence number alone cannot be compared against
  // the epoch timestamps everything else on the timeline uses.
  return { kind: "said", id: `stored-${m.seq}`, from: m.role === "user" ? "me" : "bot", text, approvals: m.approvals, files: display.files, at: 0, durableTurnId: m.turn_id, debugOnly: m.role === "assistant" && !!m.tool_calls };
}

/** Shown from the moment you hit Send until the reply lands.
 *
 * A turn against a real model runs thirty to sixty seconds — far past
 * the point where a bare animation stops reassuring and starts looking
 * hung. So it says WHO is working and HOW LONG it has been, which is
 * the difference between "still going" and "something broke".
 */
/** Returned tool results prove dispatch, not successful external effects.
 * Historical inbox names lack outcome evidence and remain labelled attempts. */
export function Receipt({ tools, attempts, tokens, cost }: { tools?: string[]; attempts?: string[]; tokens?: number; cost?: number }) {
  const ran = tools ?? [];
  if (tools === undefined && attempts === undefined && !tokens && !cost) return null;
  return (
    <div className="receipt">
      {ran.length > 0 ? (
        <>
          <span className="receipt-lbl">returned a result (not proof of success)</span>
          {ran.map((t) => <code key={t} title={t}>{toolDisplayName(t)}</code>)}
        </>
      ) : (
        <span className="receipt-lbl">no confirmed tool execution</span>
      )}
      {!!attempts?.length && <><span className="receipt-lbl">attempted · may be refused, pending or failed</span>{attempts.map((t) => <code key={t} title={t}>{toolDisplayName(t)}</code>)}</>}
      {!!tokens && <span className="receipt-num">{tokens.toLocaleString()} tokens</span>}
      {!!cost && cost > 0 && <span className="receipt-num">${cost.toFixed(4)}</span>}
    </div>
  );
}

function Working({ active }: { active: boolean }) {
  const [secs, setSecs] = useState(0);
  useEffect(() => {
    if (!active) { setSecs(0); return; }
    const t = setInterval(() => setSecs((s) => s + 1), 1000);
    return () => clearInterval(t);
  }, [active]);

  return (
    <div className="waiting">
      <span className="dots"><i /><i /><i /></span>
      <span className="waiting-txt">
        {secs < 12 ? "Thinking…" : secs < 40 ? "Preparing your reply…" : "Still waiting for the model…"}
      </span>
      {secs >= 5 && <span className="waiting-secs">{secs}s</span>}
    </div>
  );
}

function Said({ e, bot, portrait, debug = true, you }: { e: Extract<Entry, { kind: "said" }>; bot: Bot; portrait?: RoomPortrait; debug?: boolean; you?: string }) {
  // The Hearth shows each message flat, with who said it and, when known, when.
  const time = you !== undefined && e.at > 1 ? <time dateTime={new Date(e.at).toISOString()}>{clock(e.at)}</time> : null;
  if (e.from === "me") {
    if (you !== undefined) return <Message mine arriving={e.animate} data-message-id={e.id}>
      <Initial name={you} />
      <MessageBody name={you} time={time}><div className="txt"><MessageFiles files={e.files} />{e.text}</div></MessageBody>
    </Message>;
    return <Message mine arriving={e.animate} data-message-id={e.id}><Bubble><MessageFiles files={e.files} />{e.text}</Bubble></Message>;
  }
  return (
    <Message arriving={e.animate} data-message-id={e.id}>
      {portrait?.(bot.id, 32, e.pending ? "working" : undefined) ?? <Mascot id={bot.id} size={30} working={e.pending} />}
      <MessageBody name={bot.display_name || bot.id} time={time}>
        {e.approvals?.map(approval => <Approval key={approval.promptId} ask={{ ...approval, id: approval.promptId || "", reason: approval.reason || "" }} quiet onAnswered={() => {}} />)}
        {/* A notice is our own generated sentence, not model output —
            rendering it as markdown would be pretending otherwise. */}
        <Collapse open={!!e.pending && !e.text} className="reply-thinking"><Working active={!!e.pending && !e.text} /></Collapse>
        <Collapse open={!!e.text} className="reply-text">
          {e.notice
            ? <div className="txt notice">{e.text}</div>
            : <div className="txt" aria-busy={e.pending || undefined}><Markdown>{e.text}</Markdown>{e.pending && <span className="caret" aria-hidden="true" />}</div>}
        </Collapse>
        {debug && !e.notice && !e.pending && <>
          {!e.receipts?.length && <Receipt tools={e.tools} attempts={e.attempts} tokens={e.tokens} cost={e.cost} />}
          <TaskEvidence transcript={e.transcript} receipts={e.receipts} />
          {e.sessionId && !e.transcript?.length && <Transcript sessionId={e.sessionId} />}
        </>}
      </MessageBody>
    </Message>
  );
}

/** A queue item, rendered inline in the thread.
 *
 * Visually distinct from a spoken line — indented, quieter, with its
 * own affordances — because "you asked me this" and "something made me
 * do this" are different events and flattening them would misrepresent
 * who started what.
 */
/** Work this bot handed to someone else.
 *
 * Rendered as an outgoing line — indented the other way from the
 * bot's own queue — because the direction is the whole point. Without
 * it a manager bot looks like it answered you itself, when what it
 * actually did was break the ask up and give it to somebody.
 */
function Handoff({ item, names }: { item: InboxItem; names: Map<string, string> }) {
  return (
    <Link to={`/bots/${encodeURIComponent(item.recipient)}`} className="ev handoff" style={botVars(item.recipient)}>
      <span className="ev-node hand" aria-hidden="true">
        <Mascot id={item.recipient} size={18} />
      </span>
      <div className="ev-main">
        <div className="ev-meta">
          <b>passed to {names.get(item.recipient) ?? item.recipient}</b>
          <span className="ev-dot">·</span>
          <span className={`ev-state ${item.status}`}>{item.status === "done" ? "they finished" : item.status}</span>
          <span className="ev-dot">·</span>
          {when(item.created_at)}
        </div>
        <div className="ev-ttl sm">{item.subject}</div>
      </div>
    </Link>
  );
}

function AgentExchangeCard({ item, reply, viewer, names, portrait, task }: { item: InboxItem; reply?: InboxItem; viewer: string; names: Map<string, string>; portrait?: RoomPortrait; task?: TaskApproval }) {
  const outgoing = item.sender === `bot:${viewer}`;
  const sender = item.sender.slice(4);
  const peer = outgoing ? item.recipient : sender;
  const peerName = names.get(peer) || peer;
  const recipient = names.get(item.recipient) || item.recipient;
  const note = isAgentNote(item);
  const standaloneReply = isAgentReply(item);
  const value = reply ?? item;
  const progress = handoffProgress(item, value, task);
  const received = progress.received;
  const needsBody = received && (value.result === legacyAskReceipt || value.truncated_fields?.includes("result") || note && !value.result);
  const [loaded, setLoaded] = useState<{ id: string; text: string }>();
  const detailId = value.id, detailRecipient = value.recipient;
  useEffect(() => {
    if (!needsBody) return;
    let live = true;
    void api.readItem(detailRecipient, detailId).then(full => {
      if (live) setLoaded({ id: detailId, text: (full.result === legacyAskReceipt ? full.body : full.result || full.body) ?? "" });
    }).catch(() => { if (live) setLoaded({ id: detailId, text: "" }); });
    return () => { live = false; };
  }, [needsBody, detailRecipient, detailId]);

  const summary = value.result === legacyAskReceipt ? (reply ? item.result : undefined) : value.result || item.result;
  const raw = (loaded?.id === detailId ? loaded.text || summary : summary) || progress.result;
  const text = raw === "completed without a reply" ? "" : raw;
  const title = note ? `Message ${outgoing ? "to" : "from"} ${peerName}` : standaloneReply ? `Reply from ${names.get(sender) || sender}` : outgoing ? `Asked ${peerName}` : `Asked by ${peerName}`;
  const approval = item.task_id || value.task_id;
  return <article className="hb-chat-handoff" data-work-id={item.id}>
    <Link className="hb-chat-handoff-title" to={`/bots/${encodeURIComponent(peer)}?work=${encodeURIComponent(item.id)}`}>
      {portrait?.(peer, 28, value.status === "claimed" || progress.label === "Working" ? "working" : progress.action === "Review request" ? "waiting" : undefined)}
      <strong>{title}</strong><Icon name="arrowUpRight"/>
    </Link>
    {received && text ? <div className="hb-chat-handoff-reply">
      {!note && !standaloneReply && <strong>Reply from {recipient}</strong>}
      <Markdown>{text}</Markdown>
    </div> : <div className="hb-chat-handoff-state" role="status">
      {needsBody && loaded?.id !== detailId ? "Loading reply…" : progress.label}
      {progress.action && approval && <> · <Link to={`/approvals/${encodeURIComponent(approval)}`}>{progress.action}</Link></>}
    </div>}
  </article>;
}

function Work({
  names,
  item,
  botId,
  onChanged,
  arrived,
  presentation,
}: {
  item: InboxItem;
  botId: string;
  onChanged: () => void;
  names: Map<string, string>;
  arrived: boolean;
  presentation?: ConversationPresentation;
}) {
  const [open, setOpen] = useState(false);
  const detailId = useId();
  const [full, setFull] = useState<InboxItem | null>(null);
  const { pending: busy, run } = useAsyncAction();
  const [error, setError] = useState<Error | null>(null);
  const notify = useFeedback();

  useEffect(() => {
    let live = true;
    setFull(null);
    if (open)
      api
        .readItem(botId, item.id)
        .then((value) => {
          if (live) setFull(value);
        })
        .catch((e) => {
          if (live) setError(e as Error);
        });
    return () => {
      live = false;
    };
  }, [open, botId, item.id, item.status, item.attempts, item.completed_at]);

  function toggle() {
    setOpen((value) => !value);
  }
  function act(action: "retry" | "cancel") {
    if (busy) return;
    setError(null);
    run(() => updateItem(action));
  }

  async function updateItem(action: "retry" | "cancel") {
    try {
      setFull(await api.actOnItem(botId, item.id, action));
      onChanged();
      notify(action === "retry" ? "Task queued for another attempt" : "Task withdrawn");
    } catch (e) {
      setError(e as Error);
    }
  }

  const requester = item.sender === "operator" ? "you asked for this"
    : item.sender.startsWith("bot:") ? `asked by ${names.get(item.sender.slice(4)) || item.sender.slice(4)}`
    : item.sender.startsWith("user:") ? `asked by ${personName(item.sender, presentation?.user, presentation?.you)}`
    : item.sender.startsWith("notify:") ? `from ${names.get(item.sender.split(":")[1]) || item.sender.split(":")[1]}`
    : item.sender.startsWith("schedule:") ? "Scheduled work"
    : `from ${item.sender}`;
  const d = full ?? item;
  const returnMessage = !!presentation && (item.kind === "answer" || item.kind === "result") && item.status === "done";
  // A synchronous answer is in Body; its legacy result is a transport receipt.
  const inlineResult =
    returnMessage && item.kind === "answer"
      ? d.body || (d.result === "delivered inline as the answer to ask_bot" ? "" : d.result)
      : d.result;

  // What happened, as a sentence rather than a status enum. "Cancelled"
  // in a chip tells you the state; "withdrawn before anyone picked it
  // up" tells you whether to care.
  const LINE: Record<string, string> = {
    pending: "queued — nobody has picked this up yet",
    claimed: "working on it now",
    done: "done",
    failed: `failed after ${item.attempts} ${item.attempts === 1 ? "try" : "tries"}`,
    cancelled: "withdrawn before it was started",
  };

  return (
    <div className={`ev ${item.status}${arrived ? " activity-arrival" : ""}`} data-work-id={item.id}>
      {/* The rail node. Status lives here as shape and colour, so the
          text beside it can be plain language. */}
      <StatusMark status={item.status} className="ev-node" />
      <div className="ev-main">
        {/* A button, because it is one: a div with onClick cannot be
            reached by Tab and does not respond to Enter or Space. */}
        <button
          type="button"
          className={`ev-head${open ? " open" : ""}`}
          onClick={toggle}
          aria-expanded={open}
          aria-controls={detailId}
          aria-label={`${open ? "Collapse" : "Expand"}: ${item.subject || "untitled item"}`}
        >
          <span className="ev-ttl">{item.subject || (returnMessage ? "Reply from the team" : "Assignment")}</span>
          <Chevron className="ev-chevron" />
        </button>
        <div className="ev-meta">
          <StateText value={item.status} className="ev-state">
            {LINE[item.status] ?? item.status}
          </StateText>
          <span className="ev-dot">·</span>
          {requester}
          <span className="ev-dot">·</span>
          {when(item.created_at)}
          {d.task_id && (
            <Link className="ev-act" to={`/approvals/${encodeURIComponent(d.task_id)}`}>
              Review task
            </Link>
          )}
          {!d.task_id &&
            !d.truncated_fields?.includes("task_id") &&
            (item.status === "failed" || item.status === "cancelled") && (
              <button
                className="ev-act"
                onClick={(e) => {
                  e.stopPropagation();
                  act("retry");
                }}
                disabled={busy}
              >
                Try again
              </button>
            )}
          {item.status === "pending" && (
            <button
              className="ev-act"
              onClick={(e) => {
                e.stopPropagation();
                act("cancel");
              }}
              disabled={busy}
            >
              Withdraw
            </button>
          )}
        </div>
        <InboxSummaryNotice item={d} />
        {inlineResult && !open && (
          <div className="ev-body">
            <Markdown>{inlineResult}</Markdown>
          </div>
        )}
        {(!presentation || presentation.debug) && item.status === "done" && (
          <Receipt
            attempts={d.tools_used}
            tokens={d.tokens_used == null ? undefined : Number(d.tokens_used)}
            cost={d.cost_usd == null ? undefined : Number(d.cost_usd)}
          />
        )}
        {/* A failed item keeps its error, visibly. A task that vanished
            quietly is the failure the queue exists to prevent. */}
        {item.error && !open && <div className="ev-body bad">{item.error}</div>}
        {error && <Err error={error} />}
        <Collapse open={open} id={detailId}>
          <div className="ev-detail">
            <Block label="Asked" body={d.body} />
            {d.result && <Block label="Result" body={d.result} />}
            {d.error && <Block label="Error" body={d.error} bad />}
            {d.session_id && <Transcript sessionId={d.session_id} />}
          </div>
        </Collapse>
      </div>
    </div>
  );
}

/** What this bot has set itself to do on a schedule.
 *
 * Shown because its absence is the interesting case. A coordinator
 * turn reported setting a reminder and never set one, and nobody
 * caught it for the simple reason that there was nowhere to look —
 * the routine either existed or did not, and both looked identical.
 */
function Routines({ botId, active, controls }: { botId: string; active: boolean; controls: boolean }) {
  const { data, error, loading, reload } = useLoad(() => api.routines(botId), [botId]);
  const { pending, run } = useAsyncAction();
  const [editing, setEditing] = useState<string>();
  const [saving, setSaving] = useState<string>();
  const [changeError, setChangeError] = useState<Error>();
  function setEnabled(id: string, enabled: boolean) {
    if (pending) return;
    setSaving(id);
    setChangeError(undefined);
    run(() => updateRoutine(id, enabled));
  }

  async function updateRoutine(id: string, enabled: boolean) {
    try {
      await api.setRoutineEnabled(botId, id, enabled);
      reload();
    } catch (err) {
      setChangeError(err as Error);
    }
  }
  useEffect(() => {
    if (!active) return;
    const timer = setInterval(reload, 8000);
    return () => clearInterval(timer);
  }, [reload, active]);
  if (loading && !data) return null;

  return (
    <div className="panel">
      <div className="lbl">Routines</div>
      <p className="hint">
        {controls
          ? "Open a routine to change its job, timing or hob, or delete it. Past results stay in the conversation."
          : "Ask this agent to pause, resume, change, or stop a routine. Results appear in the conversation; use schedule_get to inspect its last dispatch and checkpoint."}
      </p>
      {editing && <RoutineScheduleEditor key={editing} botId={botId} id={editing} onClose={() => setEditing(undefined)} onSaved={() => { setEditing(undefined); reload(); }} />}
      {changeError && <Err error={changeError} />}
      {error ? (
        <Err error={error} />
      ) : !data || data.length === 0 ? (
        <div className="panel-empty">
          Nothing scheduled. This bot can set its own routines with
          <code>schedule_create</code> — ask it to.
        </div>
      ) : (
        <div className="col gap-sm" style={{ marginTop: 9 }}>
          {data.map((rt) => (
            <div key={rt.id} className={`routine${rt.enabled ? "" : " off"}`}>
              <div className="routine-top">
                {controls && rt.handler_ref === "agent:turn" ? <button type="button" className="btn ghost sm" onClick={() => setEditing(rt.id)}>{rt.name || rt.id}</button> : <b>{rt.name || rt.id}</b>}
                <span>{cadenceText(rt.schedule)}</span>
                {!rt.enabled && <span className="tag warn">paused</span>}
                <span className="grow" />
                {rt.enabled && (
                  <span className="meta">{rt.next_run ? `next ${when(rt.next_run)}` : "not scheduled"}</span>
                )}
                {controls && rt.handler_ref === "agent:turn" && (
                  <button
                    type="button"
                    className="btn ghost sm"
                    aria-label={`${rt.enabled ? "Pause" : "Resume"} ${rt.name || rt.id}`}
                    disabled={pending}
                    onClick={() => setEnabled(rt.id, !rt.enabled)}
                  >
                    {pending && saving === rt.id ? "Saving…" : rt.enabled ? "Pause" : "Resume"}
                  </button>
                )}
              </div>
              {rt.prompt && <div className="routine-body">{rt.prompt}</div>}
              <div className="hint">ID: {rt.id}</div>
              {rt.last_run && (
                <div className="meta" style={{ marginTop: 4 }}>
                  last ran {when(rt.last_run)}
                </div>
              )}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

/** What this bot remembers.
 *
 * Read-only on purpose: the question it answers is "why did it say
 * that", and a viewer that also let you rewrite the evidence would be
 * a worse answer to it.
 */
export function Knows({ botId }: { botId: string }) {
  const { data, error, loading, reload } = useLoad(() => api.memory(botId), [botId]);
  const [editing, setEditing] = useState<string | null>(null);
  const [text, setText] = useState("");
  const [deleting, setDeleting] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const change = async (id: string, replacement?: string) => {
    setBusy(true);
    setFailure(null);
    try {
      if (replacement === undefined) await api.deleteMemory(botId, id);
      else await api.editMemory(botId, id, replacement.trim());
      setEditing(null);
      setDeleting(null);
      await reload();
    } catch {
      setFailure("The change could not be completed. Refresh the list before trying again.");
      await reload();
    } finally {
      setBusy(false);
    }
  };
  if (loading && !data) return null;

  const records = data?.records ?? [];
  return (
    <div className="panel">
      <div className="lbl">
        What it remembers
        {data && data.total > records.length && (
          <span className="meta"> · showing {records.length} of {data.total}</span>
        )}
      </div>
      <p>Saved facts about you. Changes apply from the next reply. Your chat history stays in the conversation.</p>
      {failure && <div role="alert">{failure}</div>}
      {error ? <Err error={error} />
        : records.length === 0 ? (
          <div className="panel-empty">
            No saved facts yet. Tell your hob what you would like it to remember.
          </div>
        ) : (
          <div className="col gap-sm" style={{ marginTop: 9 }}>
            {records.map((rec) => (
              <div key={rec.id} className="know">
                {editing === rec.id ? <form onSubmit={event => { event.preventDefault(); void change(rec.id, text); }}>
                  <label>Remembered fact<textarea value={text} onChange={event => setText(event.target.value)} /></label>
                  <button className="btn sm" disabled={busy || !text.trim()}>Save</button>
                  <button className="btn ghost sm" type="button" disabled={busy} onClick={() => setEditing(null)}>Cancel</button>
                </form> : <div className="know-text">{rec.text}</div>}
                <div className="know-meta">
                  {deleting === rec.id ? <>
                    <span>Delete this fact?</span>
                    <button className="btn sm" disabled={busy} onClick={() => void change(rec.id)}>Delete fact</button>
                    <button className="btn ghost sm" disabled={busy} onClick={() => setDeleting(null)}>Keep</button>
                  </> : <>
                    <button className="btn ghost sm" disabled={busy} onClick={() => { setEditing(rec.id); setText(rec.text); setDeleting(null); }}>Edit</button>
                    <button className="btn ghost sm" disabled={busy} onClick={() => { setDeleting(rec.id); setEditing(null); }}>Delete</button>
                  </>}
                  <span className="grow" />
                  <span className="meta">{when(rec.created_at)}</span>
                </div>
              </div>
            ))}
          </div>
        )}
    </div>
  );
}

function Block({ label, body, bad }: { label: string; body?: string; bad?: boolean }) {
  if (!body) return null;
  return (
    <div>
      <div className="lbl" style={bad ? { color: "var(--bad)" } : undefined}>{label}</div>
      {/* An error is ours and stays literal — its formatting is the
          evidence. Everything else came from a model and is markdown. */}
      {bad ? (
        <div style={{ fontSize: 13.5, lineHeight: 1.7, marginTop: 5,
          whiteSpace: "pre-wrap", color: "var(--bad)" }}>{body}</div>
      ) : (
        <div style={{ marginTop: 5, color: "var(--mid)" }}><Markdown>{body}</Markdown></div>
      )}
    </div>
  );
}

function Transcript({ sessionId }: { sessionId: string }) {
  const [open, setOpen] = useState(false);
  const [msgs, setMsgs] = useState<TranscriptMessage[] | null>(null);
  const [error, setError] = useState<Error | null>(null);
  const { run } = useAsyncAction();

  function toggle() {
    const next = !open;
    setOpen(next);
    if (next && !msgs) run(loadTranscript);
  }

  async function loadTranscript() {
    try {
      setMsgs(await api.transcript(sessionId));
    } catch (e) {
      setError(e as Error);
    }
  }
  return (
    <div>
      <button
        className="btn ghost sm"
        style={{ padding: 0 }}
        onClick={toggle}
        aria-expanded={open}
        aria-label={`${open ? "▾" : "▸"} what it did`}
      >
        <Chevron /> what it did
      </button>
      {error && <Err error={error} />}
      <Collapse open={open}>
        {msgs && (
          <div className="col gap-sm" style={{ marginTop: 8, paddingLeft: 12, borderLeft: "1px solid var(--edge)" }}>
            {msgs.map((m) => (
              <div key={m.seq}>
                <div className="lbl">
                  {m.role}
                  {m.tool_calls ? ` · ${m.tool_calls} tool calls` : ""}
                </div>
                <div style={{ fontSize: 13, color: "var(--mid)", whiteSpace: "pre-wrap", marginTop: 2 }}>
                  {m.content ? <TranscriptText role={m.role}>{m.content}</TranscriptText> : "(tool calls only)"}
                </div>
              </div>
            ))}
          </div>
        )}
      </Collapse>
    </div>
  );
}

function BotHistory({ botId }: { botId: string }) {
  return <Disclosure title="Conversation and task history">
    {(hasOpened) => hasOpened && <BotHistoryList botId={botId} />}
  </Disclosure>;
}

function BotHistoryList({ botId }: { botId: string }) {
  const { data, loading, error, reload } = useLoad(() => api.botSessions(botId), [botId]);
  return <div className="pad">
    <button className="btn" onClick={reload}>Refresh history</button>
    {loading && <Spinner />}{error && <Err error={error} />}
    {!error && (data ?? []).map((session) => <section key={session.id}>
      <p>{session.title || session.id}</p><Transcript key={`${session.id}:${session.messages}`} sessionId={session.id} />
    </section>)}
    {!loading && !error && data?.length === 0 && <p>No recorded history yet.</p>}
  </div>;
}

// Sent only when changed, so a retained chain that was removed cannot block other edits.
export function modelRolePatch(saved: string | undefined, chosen: string): { model_role?: string } {
  return chosen === (saved ?? "") ? {} : { model_role: chosen };
}

function Settings({ bot, focus, onConflict, onSaved }: { bot: Bot; focus: boolean; onConflict: () => Promise<void>; onSaved: () => void }) {
  const heading = useRef<HTMLHeadingElement>(null);
  // The page itself may hold focus after arriving here.
  useEffect(() => { if (focus) moveFocus(document.getElementById("hearth-main"), heading.current); }, [focus]);
  const [emptying, setEmptying] = useState(false);
  const keepEditing = useRef<HTMLButtonElement>(null);
  const saveButton = useRef<HTMLButtonElement>(null);
  useEffect(() => { if (emptying) keepEditing.current?.focus(); }, [emptying]);
  const [f, setF] = useState({
    display_name: bot.display_name,
    description: bot.description,
    instructions: bot.instructions,
  });
  const [tools, setTools] = useState<string[]>(bot.tools);
  const [edges, setEdges] = useState<string[]>(bot.may_message);
  const [ceilings, setCeilings] = useState(bot.message_ceilings ?? {});
  const [modelRole, setModelRole] = useState(bot.model_role ?? "");
  const catalogue = useLoad(() => api.tools());
  const chains = bot.model_role_choices ?? [];
  const roster = useLoad(() => api.listBots());
  const { pending: busy, run } = useAsyncAction();
  const [error, setError] = useState<Error | null>(null);
  const [saved, setSaved] = useState(false);
  useEffect(() => {
    setSaved(false);
    setEmptying(false);
  }, [f, tools, edges, ceilings, modelRole]);
  useEffect(() => {
    if (!saved) return;
    const timer = setTimeout(() => setSaved(false), 2500);
    return () => clearTimeout(timer);
  }, [saved]);

  function save(patch?: Partial<Bot>, sure = false) {
    if (busy) return;
    // An empty list allows more, so ask before sending one.
    if (!patch && !sure && bot.tools?.length && !tools.length) return setEmptying(true);
    setEmptying(false);
    setSaved(false);
    setError(null);
    run(() => updateSettings(patch));
  }

  async function updateSettings(patch?: Partial<Bot>) {
    try {
      await api.updateBot(bot.id, {
        revision: bot.revision,
        ...(patch ?? {
          display_name: f.display_name,
          description: f.description,
          instructions: f.instructions,
          tools,
          may_message: edges,
          message_ceilings: ceilings,
          ...modelRolePatch(bot.model_role, modelRole),
        }),
      });
      setSaved(!patch);
      onSaved();
    } catch (e) {
      const now = e instanceof ApiError && e.status === 409 ? await api.getBot(bot.id).catch(() => undefined) : undefined;
      if (!now || now.revision === bot.revision) return setError(e as Error);
      // Fields left alone take the new values; edits are kept.
      const merge = <T,>(before: T, after: T) => (mine: T) => JSON.stringify(mine) === JSON.stringify(before) ? after : mine;
      setF((mine) => ({
        display_name: merge(bot.display_name, now.display_name)(mine.display_name),
        description: merge(bot.description, now.description)(mine.description),
        instructions: merge(bot.instructions, now.instructions)(mine.instructions),
      }));
      setTools(merge(bot.tools, now.tools));
      setEdges(merge(bot.may_message, now.may_message));
      setCeilings(merge(bot.message_ceilings ?? {}, now.message_ceilings ?? {}));
      setModelRole(merge(bot.model_role ?? "", now.model_role ?? ""));
      await onConflict();
      setError(new Error(`Someone else changed ${bot.display_name || bot.id} while you were editing. Your changes are still here. Check them, then try again.`));
    }
  }

  return (
    <div className="card pad col gap-lg">
      <h2 ref={heading} tabIndex={-1} style={{ alignSelf: "flex-start" }}>Settings</h2>
      <div className="field">
        <label htmlFor="bot-display-name">Display name</label>
        <input
          id="bot-display-name"
          className="in"
          value={f.display_name}
          onChange={(e) => setF({ ...f, display_name: e.target.value })}
        />
      </div>
      <div className="field">
        <label htmlFor="bot-description">Description</label>
        <input
          id="bot-description"
          className="in"
          value={f.description}
          onChange={(e) => setF({ ...f, description: e.target.value })}
        />
      </div>
      <div className="field">
        <label htmlFor="bot-instructions">Instructions</label>
        <textarea
          id="bot-instructions"
          className="ta"
          rows={7}
          value={f.instructions}
          onChange={(e) => setF({ ...f, instructions: e.target.value })}
        />
        <div className="hint">Rides on every turn this bot takes. The role, not a task.</div>
      </div>
      {(chains.length > 0 || modelRole) && (
        <div className="field">
          <label htmlFor="bot-model">Model</label>
          <select id="bot-model" className="in" value={modelRole} onChange={(e) => setModelRole(e.target.value)}>
            <option value="">Node default</option>
            {[...new Set([...chains, ...(modelRole ? [modelRole] : [])])].map((c) => (
              <option key={c} value={c}>{c}</option>
            ))}
          </select>
          <div className="hint">A chain from the node's config. Its trust floor still applies, so a chain below it runs on the default.</div>
        </div>
      )}
      <MultiSelect
        label="Tools"
        options={toolOptions(catalogue.data)}
        flagMissing={!!catalogue.data}
        value={tools}
        onChange={setTools}
        placeholder="Search tools…"
        hint={`Empty means ${everyTool(bot)}. A tool left out is one this bot is never even shown. That is how you limit what it can do. Changes apply from the next turn.`}
      />
      {bot.is_coordinator ? (
        <div className="field">
          <label>Can message</label>
          <div className="hint">
            The coordinator reaches every bot in its team automatically; the list is kept up to date as bots are added.
          </div>
        </div>
      ) : (
        <MultiSelect
          label="Can message"
          options={(roster.data ?? []).map((b) => ({ value: b.id, hint: b.display_name }))}
          value={edges}
          onChange={setEdges}
          placeholder="Search bots…"
          exclude={[bot.id]}
          hint="Who this bot may hand work to. Loops are refused — the error names the path."
        />
      )}
      {edges.map((target) => (
        <div className="field" key={target}>
          <label>
            <input type="checkbox" checked={Object.hasOwn(ceilings, target)} onChange={(e) => {
              setCeilings((previous) => {
                const next = { ...previous };
                if (e.target.checked) next[target] = { allow: [] };
                else delete next[target];
                return next;
              });
            }} /> Limit work sent to {target}
          </label>
          {Object.hasOwn(ceilings, target) && <MultiSelect
            label={`Allowed tools or risk tiers for ${target}`}
            options={[
              ...["reversible", "communicating", "irreversible"].map((value) => ({ value, label: value })),
              ...toolOptions(catalogue.data),
            ]}
            flagMissing={!!catalogue.data}
            value={ceilings[target]?.allow ?? []}
            onChange={(allow) => setCeilings((previous) => ({ ...previous, [target]: { ...previous[target], allow } }))}
            placeholder="Choose tools or tiers…"
            hint="Empty permits no tools. Only tools the recipient already has can run. Queued work keeps its saved limit."
          />}
        </div>
      ))}
      {error && <Err error={error} />}
      {emptying && <div className="col gap-sm" role="group" aria-label="Allow every tool?">
        <p role="alert">With no tools chosen, {bot.display_name || bot.id} may use {everyTool(bot)}.</p>
        <div className="row gap-sm">
          <button className="btn" onClick={() => save(undefined, true)}>Save with every tool</button>
          <button ref={keepEditing} className="btn ghost" onClick={() => { setEmptying(false); saveButton.current?.focus(); }}>Keep editing</button>
        </div>
      </div>}
      <div className="row gap-sm settings-actions">
        <button ref={saveButton} className={`btn primary${saved ? " action-saved" : ""}`} onClick={() => save()} disabled={busy}>
          {busy ? (
            "Saving…"
          ) : saved ? (
            <>
              <CheckIcon />
              Saved
            </>
          ) : (
            "Save"
          )}
        </button>
        {/* The coordinator answers your Telegram messages and the API
            refuses to remove it, so the control is absent rather than
            present and failing. */}
        {!bot.is_coordinator && (
          <button className="btn" onClick={() => save({ enabled: !bot.enabled })} disabled={busy}>
            {bot.enabled ? "Disable" : "Enable"}
          </button>
        )}
        <div className="grow" />
        <Link className="btn ghost sm" to="/config">
          Node config →
        </Link>
      </div>
    </div>
  );
}
