import { createContext, use, useCallback, useEffect, useRef, useState, type Dispatch, type ReactNode, type SetStateAction } from "react";
import { api, type Bot, type Group, type InboxItem, type TaskApproval } from "../api";
import { useChatAsks } from "../components/ChatSessions";
import { TASK_DECIDED } from "../hearth/ApprovalDrawer";
import { jobThreads, type JobThread } from "../hearth/jobThreads";
import { liveJobsForRoom } from "../hearth/liveJobs";
import { hearthApi, inQuietHours, type Snapshot } from "../hearth/model";
import { emptyDraft, type Attempts, type JobDraft } from "../hearth/newJobDraft";
import { inboxSummary, type InboxSummary } from "../hearth/presentation";
import { useTodayPanelVisibility } from "../hearth/TodayPanel";
import { sessionName } from "../hearth/WorkspaceIdentity";
import { chime } from "../lib/chime";
import type { PrefPatch } from "../hearth/prefQueue";
import { usePrefSaving } from "./usePrefSaving";

export interface Desk {
  state: Snapshot;
  user: string;
  team?: Group;
  bots: Bot[];
  coordinator?: Bot;
  inbox: InboxSummary;
  approvals: TaskApproval[];
  taskRecords: TaskApproval[];
  work: InboxItem[];
  threads: JobThread[];
  reload: () => Promise<void>;
  reloadTeam: () => Promise<void>;
  setRoster: (update: (bots: Bot[]) => Bot[]) => void;
  mutate: <T = unknown>(path: string, value: unknown) => Promise<T>;
  setMessage: (value: string) => void;
  newJob: (job?: Partial<JobDraft>) => void;
  debug: boolean;
  setDebug: (value: boolean) => void;
  showDailyBrief: boolean;
  setShowDailyBrief: (value: boolean) => void;
  dock: boolean;
  setDock: Dispatch<SetStateAction<boolean>>;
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
  userName: string;
  setTopActions: (slot: HTMLDivElement | null) => void;
  jobDraft?: JobDraft;
  jobAttempts: Attempts;
  keepJob: (draft: JobDraft) => void;
  closeJob: () => void;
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
  const [groups, setGroups] = useState<Group[]>([]);
  const [user, setUser] = useState("");
  const [userName, setUserName] = useState("");
  const [group, setGroup] = useState("");
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [dock, setDock] = useState(false);
  const seen = useRef<Set<string> | null>(null);
  const [jobDraft, setJobDraft] = useState<JobDraft>();
  // Keeps what was typed when New job closes.
  const keptJob = useRef(emptyDraft);
  // Stops a job starting twice if its reply is lost.
  const [jobAttempts] = useState<Attempts>(() => new Map());
  const newJob = useCallback((job?: Partial<JobDraft>) => setJobDraft(keptJob.current = { ...(keptJob.current.text.trim() ? keptJob.current : emptyDraft), ...job }), []);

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
      const data = await hearthApi.get<Snapshot>();
      if (turn < shown.current) return;
      shown.current = turn;
      setState(data);
      setError("");
      const ids = new Set((data.deliveries || []).filter(d => d.kind === "result").map(d => d.id));
      const fresh = seen.current && [...ids].some(id => !seen.current!.has(id));
      if (fresh && !document.hidden && data.prefs.sound && !inQuietHours(data.prefs)) void chime();
      seen.current = ids;
    } catch (e) {
      if (turn >= shown.current) setError((e as Error).message);
    }
  }, []);

  const acceptPrefs = useCallback((patch: PrefPatch) => {
    shown.current = ++asked.current;
    setState(now => now && { ...now, prefs: { ...now.prefs, ...patch } });
  }, []);
  const prefSaving = usePrefSaving(acceptPrefs, setMessage);

  const loadContext = useCallback(async () => {
    const epoch = rosterEpoch.current;
    try {
      const [bots, teams, session] = await Promise.all([api.listBots(), api.listGroups(), api.session()]);
      if (epoch === rosterEpoch.current) setRoster(bots);
      setGroups(teams);
      setUser(session.user_id);
      setUserName(sessionName(session));
    } catch (e) {
      setError((e as Error).message);
    }
  }, []);

  const updateRoster = useCallback((update: (bots: Bot[]) => Bot[]) => { rosterEpoch.current++; setRoster(update); }, []);

  useEffect(() => {
    void loadContext();
    void load();
    const timer = setInterval(() => {
      if (!document.hidden) void load();
    }, 2200);
    return () => clearInterval(timer);
  }, [load, loadContext]);

  useEffect(() => {
    let live = true;
    const refresh = () => {
      void api.taskApprovals().then(data => {
        if (live) setApprovals(data.records || []);
      }).catch(() => {});
      void api.activity(120).then(data => {
        if (live) setWork(data);
      }).catch(() => {});
    };
    refresh();
    const interval = setInterval(() => {
      if (!document.hidden) refresh();
    }, 7000);
    const completed = () => {
      refresh();
      void loadContext();
    };
    window.addEventListener("lobslaw:chat-completed", completed);
    window.addEventListener(TASK_DECIDED, refresh);
    return () => {
      live = false;
      clearInterval(interval);
      window.removeEventListener("lobslaw:chat-completed", completed);
      window.removeEventListener(TASK_DECIDED, refresh);
    };
  }, [loadContext]);

  async function mutate<T,>(path: string, value: unknown) {
    const result = await hearthApi.post<T>(path, value);
    await load();
    return result;
  }

  function retry() {
    void load();
    void loadContext();
  }

  const team = groups.find(g => g.id === group) || groups.find(g => g.is_default) || groups[0];
  const [showDailyBrief, setShowDailyBrief] = useTodayPanelVisibility(user, team?.id);
  const bots = roster.filter(b => !team || b.group_id === team.id);
  const coordinator = bots.find(b => b.is_coordinator && b.enabled) || bots.find(b => b.enabled);
  const summary = inboxSummary(state, team?.id, bots, approvals, sessions);
  // Work started in chat belongs to the lead.
  const leadWork = coordinator ? liveJobsForRoom(coordinator.id, bots.map(b => b.id), [], work, approvals).jobs : [];
  const threads = jobThreads({ jobs: state?.jobs || [], live: leadWork, lead: coordinator?.id, deliveries: state?.deliveries || [] })
    .filter(thread => thread.kind === "chat" || !team || thread.job?.team === team.id);
  const [topActions, setTopActions] = useState<HTMLDivElement | null>(null);

  const desk = {
    state, user, team, bots, coordinator, inbox: summary, approvals: summary.requests, taskRecords: approvals, work, threads,
    reload: load, reloadTeam: loadContext, setRoster: updateRoster, mutate, setMessage, newJob,
    debug, setDebug, showDailyBrief, setShowDailyBrief, dock, setDock, topActions, setTopActions, prefSaving,
    error, retry, message, groups, setGroup, userName,
    jobDraft, jobAttempts, keepJob: (draft: JobDraft) => { keptJob.current = draft; }, closeJob: () => setJobDraft(undefined),
  };
  return <Context value={desk}>{children}</Context>;
}
