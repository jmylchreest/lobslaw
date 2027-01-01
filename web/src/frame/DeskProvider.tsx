import { createContext, use, useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { useNavigate } from "react-router-dom";
import { api, type Bot, type Group, type InboxItem, type TaskApproval } from "../api";
import { useChatAsks } from "../components/ChatSessions";
import { TASK_DECIDED } from "../lib/taskDecision";
import { jobThreads, type JobThread } from "../lib/jobThreads";
import { liveJobsForRoom } from "../lib/liveJobs";
import { noFollowUp, type FollowUp } from "../lib/followUp";
import { hearthApi, inQuietHours, type Snapshot } from "../lib/model";
import { emptyDraft, type Attempts, type FormDraft, type JobDraft } from "../lib/newJobDraft";
import { kept, type Kept } from "../lib/kept";
import { noAnswers, type LearnedState } from "../lib/learnedAnswers";
import { emptyAdd, type AddState } from "../lib/newHob";
import { inboxSummary, type InboxSummary } from "../lib/presentation";
import type { Saving } from "../lib/sent";
import { blankWatch, type WatchFields, type WatchMemory } from "../lib/watchFields";
import { sessionName } from "./WorkspaceIdentity";
import { chime } from "../lib/chime";
import { keepChanging, laterNote, notesRead, stillHere, type ReadNote } from "../lib/hobChanges";
import { approvalReader } from "../lib/approvalReader";
import { inTime, whyNot } from "../lib/inTime";
import { ACTIVITY_LIMIT, reachesBack, type Reads } from "../lib/standing";
import { takingTurns } from "../lib/takingTurns";
import type { PrefPatch } from "../lib/prefQueue";
import { useKeptForm, type KeptForm } from "./useKeptForm";
import { usePrefSaving } from "./usePrefSaving";

interface JobMemory extends Saving {
  draft: FormDraft; attempts: Attempts;
  /** Held until New job reads it; never kept in history. */
  handover?: Partial<JobDraft>;
}

export interface Desk {
  /** What Add a hob holds for a workshop. */
  keptAdd: (team: string) => Kept<AddState>;
  /** What each report's follow-up form holds. */
  keptFollowUp: (artifact: string) => Kept<FollowUp>;
  /** Answers on what hobs learned, until each is known. */
  keptLearned: Kept<LearnedState>;
  state: Snapshot;
  user: string;
  /** The signed-in person's display name, for chat. */
  userName: string;
  team?: Group;
  bots: Bot[];
  /** Every hob, in any workshop. */
  roster: Bot[];
  jobStops: Set<string>;
  /** Jobs whose Start again is still on its way. */
  restarting: ReadonlySet<string>;
  setRestarting: (id: string, on: boolean) => void;
  groups: Group[];
  setGroup: (id: string) => void;
  coordinator?: Bot;
  inbox: InboxSummary;
  approvals: TaskApproval[];
  taskRecords: TaskApproval[];
  work: InboxItem[];
  threads: JobThread[];
  /** Whether each read is current. */
  read: Reads;
  /** Reads everything again. */
  check: () => Promise<void>;
  reload: () => Promise<void>;
  reloadTeam: () => Promise<void>;
  arrive: (bot: Bot) => void;
  setRoster: (update: (bots: Bot[]) => Bot[]) => void;
  /** Shows a saved note, unless the page has read a later one. */
  showNote: (bot: string, saved: ReadNote, over: string | undefined) => void;
  mutate: <T = unknown>(path: string, value: unknown, signal?: AbortSignal) => Promise<T>;
  setMessage: (value: string) => void;
  newJob: (job?: Partial<JobDraft>) => void;
  jobForm: KeptForm<JobMemory, string>;
  watchForm: KeptForm<WatchMemory, WatchFields>;
  debug: boolean;
  setDebug: (value: boolean) => void;
  /** Where a chat puts its buttons on phones. */
  topActions: HTMLDivElement | null;
  prefSaving: ReturnType<typeof usePrefSaving>;
}

/** Adds what only the frame uses. State may still be loading. */
export interface FrameDesk extends Omit<Desk, "state"> {
  state?: Snapshot;
  error: string;
  retry: () => void;
  message: string;
  groups: Group[];
  setGroup: (id: string) => void;
  setTopActions: (slot: HTMLDivElement | null) => void;
}

const Context = createContext<FrameDesk | null>(null);
export const useFrameDesk = () => use(Context)!;
/** For pages, which only render once state has loaded. */
export const useDesk = () => use(Context) as Desk;

export function DeskProvider({ children }: { children: ReactNode }) {
  const sessions = useChatAsks();
  const [debug, setDebugMode] = useState(() => localStorage.getItem("hob-chat-debug") === "true");
  const [approvals, setApprovals] = useState<TaskApproval[]>([]);
  const [work, setWork] = useState<InboxItem[]>([]);
  const [state, setState] = useState<Snapshot>();
  const [roster, setRoster] = useState<Bot[]>([]);
  // Goes up when a hob changes, so slower reads are dropped.
  const rosterEpoch = useRef(0);
  // A saved arrival stays until a list read includes it.
  const arrivals = useRef(new Set<string>());
  useLayoutEffect(() => {
    for (const id of arrivals.current) if (!roster.some(bot => bot.id === id && stillHere(bot))) arrivals.current.delete(id);
  }, [roster]);
  const [groups, setGroups] = useState<Group[]>([]);
  const [user, setUser] = useState("");
  const [userName, setUserName] = useState("");
  const [group, setGroup] = useState("");
  const [loadError, setLoadError] = useState("");
  const [message, setMessage] = useState("");
  const [read, setRead] = useState<Reads>({});
  const mark = useCallback(<K extends keyof Reads>(source: K, current: Reads[K]) => setRead(now => now[source] === current ? now : { ...now, [source]: current }), []);
  const [contextError, setContextError] = useState("");
  // A failed hob list is asked for again with each poll.
  const hobsFailed = useRef(false);
  const seen = useRef<Set<string> | null>(null);
  // Jobs asked to stop, which the server still shows as working.
  const jobStops = useRef(new Set<string>()).current;
  // Attempts stop a job starting twice if its reply is lost.
  const jobForm = useKeptForm<FormDraft, JobMemory, string>(() => ({ draft: emptyDraft, attempts: new Map() }), emptyDraft, (draft, text) => draft.text === text);
  const watchForm = useKeptForm<WatchFields, WatchMemory, WatchFields>(() => ({ draft: blankWatch }), blankWatch, Object.is);
  const { memory } = jobForm;
  const navigate = useNavigate();
  const newJob = useCallback((job: Partial<JobDraft> = {}) => {
    memory.handover = job;
    navigate("/jobs/new");
  }, [memory, navigate]);
  const [restarting, setRestartingJobs] = useState<ReadonlySet<string>>(new Set<string>());
  const setRestarting = useCallback((id: string, on: boolean) => setRestartingJobs(ids => {
    const next = new Set(ids);
    if (on) next.add(id); else next.delete(id);
    return next;
  }), []);
  // A job seen not working has nothing left to stop.
  useEffect(() => { for (const job of state?.jobs ?? []) if (job.state !== "working") jobStops.delete(job.id); }, [state, jobStops]);
  const [addStores] = useState(() => new Map<string, Kept<AddState>>());
  const keptAdd = useCallback((team: string) => {
    const store = addStores.get(team) ?? kept(emptyAdd);
    addStores.set(team, store);
    return store;
  }, [addStores]);
  const [followUps] = useState(() => new Map<string, Kept<FollowUp>>());
  const keptFollowUp = useCallback((artifact: string) => {
    const store = followUps.get(artifact) ?? kept(noFollowUp);
    followUps.set(artifact, store);
    return store;
  }, [followUps]);
  const [keptLearned] = useState(() => kept(noAnswers));

  function setDebug(value: boolean) {
    localStorage.setItem("hob-chat-debug", String(value));
    setDebugMode(value);
  }

  // An older answer must not replace a newer one.
  const asked = useRef(0);
  const shown = useRef(0);

  const load = useCallback(async () => {
    const turn = ++asked.current;
    try {
      const data = await hearthApi.get<Snapshot>("", inTime());
      if (turn < shown.current) return;
      shown.current = turn;
      lastRead.current = Date.now();
      setState(data);
      setLoadError("");
      mark("workspace", true);
      const ids = new Set((data.deliveries || []).filter(d => d.kind === "result").map(d => d.id));
      const fresh = seen.current && [...ids].some(id => !seen.current!.has(id));
      if (fresh && !document.hidden && data.prefs.sound && !inQuietHours(data.prefs)) void chime();
      seen.current = ids;
    } catch (e) {
      if (turn < shown.current) return;
      setLoadError(whyNot(e));
      mark("workspace", false);
    }
  }, [mark]);

  // Shows what the server took; an older read can't undo it.
  const accept = useCallback((change: (now: Snapshot) => Partial<Snapshot>) => {
    shown.current = ++asked.current;
    setState(now => now && { ...now, ...change(now) });
  }, []);
  const acceptPrefs = useCallback((patch: PrefPatch) => accept(now => ({ prefs: { ...now.prefs, ...patch } })), [accept]);
  const showNote = useCallback((bot: string, saved: ReadNote, over: string | undefined) =>
    accept(({ notes, revision }) => ({ notes: { ...notes, [bot]: laterNote({ note: notes?.[bot] || "", revision }, saved, over) } })), [accept]);
  useLayoutEffect(() => { if (state) notesRead(user, state.notes ?? {}); }, [state, user]);
  const prefSaving = usePrefSaving(acceptPrefs, setMessage);

  const listAsked = useRef(0);
  const listShown = useRef(0);
  // When the workshop was last read, to tell an old answer apart.
  const lastRead = useRef(0);
  const loadContext = useCallback(async () => {
    const turn = ++listAsked.current;
    const epoch = rosterEpoch.current;
    try {
      const [bots, teams, session] = await Promise.all([api.listBots(inTime()), api.listGroups(inTime()), api.session(inTime())]);
      if (epoch === rosterEpoch.current && turn > listShown.current) {
        listShown.current = turn;
        for (const bot of bots) arrivals.current.delete(bot.id);
        const pending = new Set(arrivals.current);
        setRoster(old => keepChanging([...bots, ...old.filter(bot => pending.has(bot.id) && stillHere(bot))], old));
      }
      setGroups(teams);
      setUser(session.user_id);
      setUserName(sessionName(session));
      hobsFailed.current = false;
      setContextError("");
      mark("hobs", true);
    } catch (e) {
      setContextError(whyNot(e));
      hobsFailed.current = true;
      mark("hobs", false);
    }
  }, [mark]);

  const updateRoster = useCallback((update: (bots: Bot[]) => Bot[]) => { rosterEpoch.current++; setRoster(update); }, []);
  const arrive = useCallback((bot: Bot) => {
    arrivals.current.add(bot.id);
    updateRoster(bots => [...bots.filter(other => other.id !== bot.id), bot]);
  }, [updateRoster]);

  useEffect(() => {
    void loadContext();
    void load();
    const timer = setInterval(() => {
      if (document.hidden) return;
      void load();
      if (hobsFailed.current || arrivals.current.size) void loadContext();
    }, 2200);
    return () => clearInterval(timer);
  }, [load, loadContext]);

  const [readApprovals] = useState(() => {
    const read = approvalReader();
    return takingTurns(async everything => {
      try {
        const { records, partial } = await read(everything);
        setApprovals(records);
        mark("approvals", !partial);
      } catch {
        mark("approvals", false);
      }
    });
  });
  const [readActivity] = useState(() => takingTurns(async () => {
    try {
      const items = await api.activity(ACTIVITY_LIMIT, inTime());
      setWork(items);
      mark("activity", reachesBack(items) || "part");
    } catch {
      mark("activity", false);
    }
  }));
  const refresh = useCallback(async (pressing = false) => { await Promise.all([readApprovals(pressing), readActivity(pressing)]); }, [readApprovals, readActivity]);

  useEffect(() => {
    void refresh();
    const poll = () => { if (!document.hidden) void refresh(); };
    const interval = setInterval(poll, 7000);
    const back = () => {
      if (document.hidden) return;
      // After a minute away, nothing read before says who is free.
      if (lastRead.current && Date.now() - lastRead.current > 60_000) setRead(now => ({ hobs: now.hobs }));
      void load();
      void refresh();
    };
    const completed = () => {
      void refresh(true);
      void loadContext();
    };
    const decided = () => void refresh(true);
    document.addEventListener("visibilitychange", back);
    window.addEventListener("lobslaw:chat-completed", completed);
    window.addEventListener(TASK_DECIDED, decided);
    return () => {
      clearInterval(interval);
      document.removeEventListener("visibilitychange", back);
      window.removeEventListener("lobslaw:chat-completed", completed);
      window.removeEventListener(TASK_DECIDED, decided);
    };
  }, [refresh, load, loadContext]);

  // A hob added elsewhere may be asking. Deleted ones looked up once.
  const lookedFor = useRef(new Set<string>());
  const strangers = read.hobs ? [...new Set([...approvals.map(task => task.actor.replace(/^bot:/, "")), ...(state?.jobs ?? []).map(job => job.bot)])]
    .filter(id => id && !id.includes(":") && !roster.some(bot => bot.id === id)).sort().join() : "";
  useEffect(() => {
    const fresh = strangers.split(",").filter(id => id && !lookedFor.current.has(id));
    if (!fresh.length) return;
    for (const id of fresh) lookedFor.current.add(id);
    void loadContext();
  }, [strangers, loadContext]);

  const check = useCallback(async () => { await Promise.all([load(), loadContext(), refresh(true)]); }, [load, loadContext, refresh]);

  async function mutate<T,>(path: string, value: unknown, signal?: AbortSignal) {
    const result = await hearthApi.post<T>(path, value, signal);
    await load();
    return result;
  }

  function retry() {
    void load();
    void loadContext();
  }

  const error = loadError || contextError;
  const team = groups.find(g => g.id === group) || groups.find(g => g.is_default) || groups[0];
  const bots = roster.filter(b => stillHere(b) && (!team || b.group_id === team.id));
  const coordinator = bots.find(b => b.is_coordinator && b.enabled) || bots.find(b => b.enabled);
  const summary = inboxSummary(state, team?.id, bots, approvals, sessions);
  // Work started in chat belongs to the lead.
  const leadWork = coordinator ? liveJobsForRoom(coordinator.id, bots.map(b => b.id), [], work, approvals, new Set(roster.map(b => b.id))).jobs : [];
  const threads = jobThreads({ jobs: state?.jobs || [], live: leadWork, lead: coordinator?.id, deliveries: state?.deliveries || [] })
    .filter(thread => thread.kind === "chat" || !team || thread.job?.team === team.id);
  const [topActions, setTopActions] = useState<HTMLDivElement | null>(null);

  const desk = {
    state, user, team, bots, roster, jobStops, restarting, setRestarting, coordinator, inbox: summary, approvals: summary.requests, taskRecords: approvals, work, threads, read, check,
    reload: load, reloadTeam: loadContext, arrive, setRoster: updateRoster, showNote, mutate, setMessage, newJob, jobForm, watchForm,
    debug, setDebug, topActions, setTopActions, prefSaving,
    error, retry, message, groups, setGroup, userName,
    keptAdd, keptFollowUp, keptLearned,
  };
  return <Context value={desk}>{children}</Context>;
}
