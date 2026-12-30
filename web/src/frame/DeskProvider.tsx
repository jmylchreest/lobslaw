import { createContext, use, useCallback, useEffect, useRef, useState, type Dispatch, type ReactNode, type SetStateAction } from "react";
import { useNavigate } from "react-router-dom";
import { api, type Bot, type Group, type InboxItem, type TaskApproval } from "../api";
import { useChatAsks } from "../components/ChatSessions";
import { TASK_DECIDED } from "../hearth/ApprovalDrawer";
import { jobThreads, type JobThread } from "../hearth/jobThreads";
import { liveJobsForRoom } from "../hearth/liveJobs";
import { hearthApi, inQuietHours, type Snapshot } from "../hearth/model";
import { emptyDraft, type Attempts, type FormDraft, type JobDraft } from "../hearth/newJobDraft";
import { inboxSummary, type InboxSummary } from "../hearth/presentation";
import { useTodayPanelVisibility } from "../hearth/TodayPanel";
import { sessionName } from "../hearth/WorkspaceIdentity";
import { chime } from "../lib/chime";

/** What outlives the New job page. */
export interface JobForm {
  /** Held in a ref, so typing redraws nothing else. */
  memory: {
    draft: FormDraft; attempts: Attempts;
    /** What a button brought, until New job reads it. Never kept in history. */
    handover?: Partial<JobDraft>;
    /** Schedules whose reply was lost, with the ones there before. */
    lost: Map<string, string[]>;
  };
  sending: boolean;
  setSending: (sending: boolean) => void;
  /** Goes up when the draft is cleared, to redraw the page. */
  round: number;
  /** Clears the draft, unless it has changed since these words were sent. */
  clear: (text: string) => void;
}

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
  jobForm: JobForm;
  debug: boolean;
  setDebug: (value: boolean) => void;
  showDailyBrief: boolean;
  setShowDailyBrief: (value: boolean) => void;
  dock: boolean;
  setDock: Dispatch<SetStateAction<boolean>>;
  /** Where a chat puts its buttons on phones. */
  topActions: HTMLDivElement | null;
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
  // Attempts stop a job starting twice if its reply is lost.
  const [memory] = useState<JobForm["memory"]>(() => ({ draft: emptyDraft, attempts: new Map(), lost: new Map() }));
  const [sending, setSending] = useState(false);
  const [round, setRound] = useState(0);
  const navigate = useNavigate();
  const newJob = useCallback((job: Partial<JobDraft> = {}) => {
    memory.handover = job;
    navigate("/jobs/new");
  }, [memory, navigate]);
  const jobForm: JobForm = {
    memory, sending, setSending, round,
    clear: text => {
      if (memory.draft.text !== text) return;
      memory.draft = emptyDraft;
      setRound(r => r + 1);
    },
  };

  function setDebug(value: boolean) {
    localStorage.setItem("hob-chat-debug", String(value));
    setDebugMode(value);
  }

  const load = useCallback(async () => {
    try {
      const data = await hearthApi.get<Snapshot>();
      setState(data);
      setError("");
      const ids = new Set((data.deliveries || []).filter(d => d.kind === "result").map(d => d.id));
      const fresh = seen.current && [...ids].some(id => !seen.current!.has(id));
      if (fresh && !document.hidden && data.prefs.sound && !inQuietHours(data.prefs)) void chime();
      seen.current = ids;
    } catch (e) {
      setError((e as Error).message);
    }
  }, []);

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
    reload: load, reloadTeam: loadContext, setRoster: updateRoster, mutate, setMessage, newJob, jobForm,
    debug, setDebug, showDailyBrief, setShowDailyBrief, dock, setDock, topActions, setTopActions,
    error, retry, message, groups, setGroup, userName,
  };
  return <Context value={desk}>{children}</Context>;
}
