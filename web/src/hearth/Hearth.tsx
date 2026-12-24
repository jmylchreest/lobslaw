import { createContext, useCallback, use, useEffect, useId, useRef, useState, useTransition, type ReactNode } from "react";
import { Link, Navigate, NavLink, Route, Routes, useLocation, useMatch, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { api, type Bot, type Group, type InboxItem, type TaskApproval } from "../api";
import { Markdown } from "../components/Markdown";
import { useChatSessions } from "../components/ChatSessions";
import { MascotPortrait } from "../components/Mascot";
import { BotRoom } from "../routes/BotRoom";
import { useLoad } from "../components/ui";
import { startersFor } from "./hobStarters";
import { NewBot } from "../routes/NewBot";
import { TaskApprovals } from "../routes/TaskApprovals";
import { LearnedReviews } from "../routes/LearnedReviews";
import { ArtifactView, Library, Shared } from "./library";
import { GiveJob, Schedules, Settings, MonitorForm } from "./forms";
import { SystemSettings } from "./SystemSettings";
import { date, hearthApi, inQuietHours, labels, reportChatPath, type Artifact, type Delivery, type Snapshot } from "./model";
import { Icon, type IconName } from "./Icon";
import { ReportReading, readReportSections } from "./ReportReading";
import { HobPortrait, PortraitSlots, workshopPortraits } from "./HobPortrait";
import { ScheduleReceiptCard, useScheduleReceipts } from "./ScheduleReceiptCard";
import type { ConversationPresentation } from "../routes/BotRoom";
import { CatchUpButton, TodayPanel, TodaySheet, useTodayColumn, useTodayPanelVisibility } from "./TodayPanel";
import { TeachOnce } from "./TeachOnce";
import { botName, clock, deliveryKind, deliveryTag, deliveryUpdate, fileKilobytes, groupDeliveries, hobRole, hobStatus, inboxSummary, isActiveJob, isSampleRequest, listTime, approveVersion, needsYouLabel, plainText, requestCopy, type InboxSummary } from "./presentation";
import { pageTitle } from "./pageTitle";
import { ApprovalDrawerProvider, PendingRequestCard, RequestActions, TASK_DECIDED } from "./ApprovalDrawer";
import { Team } from "./Team";
import { HobManage, removeHob, setWorking } from "./HobManage";
import { progressForHob, progressView, serverNow } from "./progress";
import { usePhoneLayout, WorkspaceHeader } from "./WorkspaceHeader";
import { MoreTab } from "./MoreSheet";
import { NeedsYouBanner, PhoneChips } from "./PhoneBar";
import { BOARD_PATH, hobRequests } from "./phone";
import { AccountMenu, HomeWordmark, personName, sessionName, WorkspaceIdentity } from "./WorkspaceIdentity";
import { useHearthTheme } from "./hearthTheme";
import { CommandBar } from "./CommandBar";
import { isCommandShortcut } from "./commandItems";
import { AllJobs, JobThreadRows, JobThreadView } from "./JobThread";
import { channelThreads, jobThreads, threadLabel, type JobThread } from "./jobThreads";
import { liveJobsForRoom } from "./liveJobs";
import { Board } from "./Board";
import { isDockShortcut } from "./boardCards";
import "./workshop.css";
import "./styles/today.css";
import "./styles/drawer.css";
import "./styles/new-job.css";
import { NewJob } from "./NewJob";
import { emptyDraft, type Attempts, type JobDraft } from "./newJobDraft";
import "./styles/inbox.css";
import "./styles/team.css";
import "./styles/schedule.css";
import "./styles/command-bar.css";
import "./styles/progress.css";
import "./styles/thread.css";
import "./styles/board.css";
import "./styles/phone.css";

interface Desk { inbox:InboxSummary; work:InboxItem[]; state:Snapshot; bots:Bot[]; team?:Group; user:string; reload:()=>Promise<void>; setRoster:(update:(bots:Bot[])=>Bot[])=>void; mutate:<T = unknown>(path:string,value:unknown)=>Promise<T>; setMessage:(value:string)=>void; coordinator?:Bot; approvals:TaskApproval[]; taskRecords:TaskApproval[]; debug:boolean; setDebug:(value:boolean)=>void; showDailyBrief:boolean; setShowDailyBrief:(value:boolean)=>void; threads:JobThread[]; newJob:(job?:Partial<JobDraft>)=>void; topActions:HTMLDivElement|null }
const Context = createContext<Desk | null>(null);
export const useDesk = () => use(Context)!;
export function Badge({state}:{state:string}) {return <span className={`hb-badge ${state}`}>{labels[state]||state}</span>}
export const Portrait = HobPortrait;
const renderHearthPortrait = (id: string, size: number, state?: "working" | "waiting") => <Portrait bot={id} size={size} state={state}/>;
function pulseStatus(state:Snapshot|undefined) {
  const at=Date.parse(state?.last||"");
  if(!Number.isFinite(at) || state?.last.startsWith("0001")) return {warning:true,label:"Checking the Hearth", time:"Waiting for the first check"};
  const seconds=Math.max(0,(Date.now()-at)/1000);
  if(seconds>45) return {warning:true,label:"Last Hearth check", time:date(state?.last)};
  return {warning:false,label:"Hearth is awake", time:seconds<10?"Checked just now":`Checked ${Math.floor(seconds)} seconds ago`};
}
function isToday(value:string) {return new Date(value).toDateString() === new Date().toDateString()}
const closedWork = new Set(["done", "failed", "cancelled"]);
const applePlatform = () => typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform);
function excerpt(text:string) {
  const plain=plainText(text).split(/\n\s*\n/)[0].replace(/^[ \t]*[-+] /gm,"").replace(/\s*\n\s*/g," · ");
  return plain.length>102?plain.slice(0,100).replace(/\s+\S*$/,"…"):plain;
}
export function Button({children,onClick,tone="",pressed,disabled}:{children:ReactNode;onClick:()=>void;tone?:string;pressed?:boolean;disabled?:boolean}){return <button className={`hb-btn ${tone}`} type="button" aria-pressed={pressed} disabled={disabled} onClick={onClick}>{children}</button>}
let audio:AudioContext|undefined;
export async function chime(){try{audio ||= new AudioContext();await audio.resume();for(const [i,n] of [485,625].entries()){const t=audio.currentTime+i*.11,o=audio.createOscillator(),g=audio.createGain();o.frequency.value=n;g.gain.setValueAtTime(.035,t);g.gain.exponentialRampToValueAtTime(.0001,t+.2);o.connect(g);g.connect(audio.destination);o.start(t);o.stop(t+.21)}}catch{/* This browser doesn't allow sound. */}}

export function Hearth() {
  // Schedules says when checks are paused, so other places don't repeat it there. Matched as the router does, so /schedules/ and /Schedules count too.
  const onSchedules = !!useMatch({ path: "/schedules", end: true });
  const { sessions } = useChatSessions();
  const [debug, setDebugMode] = useState(() => localStorage.getItem("hob-chat-debug") === "true");
  const [approvals, setApprovals] = useState<TaskApproval[]>([]);
  const [work, setWork] = useState<InboxItem[]>([]);
  const [state, setState] = useState<Snapshot>();
  const [roster, setRoster] = useState<Bot[]>([]);
  // Hob writes bump this epoch, so a read in flight when one lands knows its list is stale.
  const rosterEpoch = useRef(0);
  const [groups, setGroups] = useState<Group[]>([]);
  const [user, setUser] = useState("");
  const [userName, setUserName] = useState("");
  const [group, setGroup] = useState("");
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [commandOpen, setCommandOpen] = useState(false);
  useEffect(() => {
    // Registered only while the Hearth is mounted, so ⌘K does nothing on the rest of the console.
    const open = (event: KeyboardEvent) => {
      if (!isCommandShortcut(event)) return;
      event.preventDefault();
      setCommandOpen(true);
    };
    document.addEventListener("keydown", open);
    return () => document.removeEventListener("keydown", open);
  }, []);
  const onBoard = !!useMatch({ path: "/board", end: true });
  const [dock, setDock] = useState(false);
  const seen = useRef<Set<string> | null>(null);
  const [jobDraft, setJobDraft] = useState<JobDraft>();
  // Kept after New job closes, so reopening it finds what was typed.
  const keptJob = useRef(emptyDraft);
  // Outlives the dialog, so a job whose reply was lost is never started twice.
  const [jobAttempts] = useState<Attempts>(() => new Map());
  const newJob = useCallback((job?: Partial<JobDraft>) => setJobDraft(keptJob.current = { ...(keptJob.current.text.trim() ? keptJob.current : emptyDraft), ...job }), []);
  const { key: visit } = useLocation();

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

  // Roster writes go through here so the epoch above marks reads that started before them.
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
  const teamApprovals = summary.requests;
  // Hearth jobs are narrowed to this workshop's; work started in chat belongs to its lead.
  const leadWork = coordinator ? liveJobsForRoom(coordinator.id, bots.map(b => b.id), [], work, approvals).jobs : [];
  const threads = jobThreads({ jobs: state?.jobs || [], live: leadWork, lead: coordinator?.id, deliveries: state?.deliveries || [] })
    .filter(thread => thread.kind === "chat" || !team || thread.job?.team === team.id);
  // Layout follows the route <Routes> renders: useMatch decodes the path and matches it as the routes below do.
  const home = !!useMatch("/");
  const botRoute = useMatch("/bots/:botId"), newBot = !!useMatch("/bots/new");
  const chatBot = newBot ? undefined : botRoute?.params.botId;
  const threadRoute = useMatch("/threads/:threadId");
  const chat = home || !!chatBot || !!threadRoute;
  // The hob list is chat navigation, so only chat and job threads show it; every other page is full width.
  const threadPage = [useMatch("/threads"), useMatch("/jobs/:jobId")].some(Boolean);
  const wide = !chat && !threadPage;
  const approvalsRoute = !!useMatch("/approvals/*");
  const profileRoute = useMatch("/hobs/:botId");
  const details = [useMatch("/inbox/:deliveryId"), useMatch("/artifacts/:artifactId"), profileRoute, useMatch("/jobs/:jobId")];
  const mobileDetail = details.some(Boolean);
  const titleBot = chatBot ?? profileRoute?.params.botId;
  const place = threadRoute ? threads.find(t => t.id === threadRoute.params.threadId)?.title : titleBot && botName(bots, titleBot);
  const title = pageTitle(useLocation(), summary.needsYou, place);
  const pulse = pulseStatus(state);
  const phone = usePhoneLayout();
  const { theme } = useHearthTheme();
  const navIds = useId();
  // On phones the room's buttons sit in the header's top row, so the hob's name row can go.
  const [topActions, setTopActions] = useState<HTMLDivElement | null>(null);
  const docking = onBoard && !phone;
  useEffect(() => {
    if (!docking) return;
    const toggle = (event: KeyboardEvent) => {
      if (!isDockShortcut(event)) return;
      event.preventDefault();
      setDock(open => !open);
    };
    document.addEventListener("keydown", toggle);
    return () => document.removeEventListener("keydown", toggle);
  }, [docking]);
  // Desktop sections sit in the header; phones keep a bottom bar, with the rest under More.
  const sections: { to: string; icon: IconName; label: string }[] = phone ? [
    { to: "/", icon: "chat", label: "Chat" },
    { to: BOARD_PATH, icon: "board", label: "Board" },
    { to: "/inbox", icon: "inbox", label: "Inbox" },
    { to: "/schedules", icon: "clock", label: "Schedules" },
  ] : [
    { to: "/", icon: "chat", label: "Chat" },
    { to: "/board", icon: "board", label: "Board" },
    { to: "/inbox", icon: "inbox", label: "Inbox" },
    { to: "/schedules", icon: "clock", label: "Schedules" },
    { to: "/artifacts", icon: "files", label: "Files" },
    { to: "/hobs", icon: "hobs", label: "Team" },
  ];
  const sectionNav = (
    <nav className={phone ? "hb-tabbar" : "hb-tabs"} aria-label="Sections">
      {sections.map(({ to, icon, label }, index) => {
        // Counts describe the link, so its name stays the section's name.
        const needs = to === "/inbox" ? summary.needsYou : 0;
        const unread = to === "/inbox" ? summary.unread : 0;
        const id = `${navIds}-${index}`;
        const meta = [needs > 0 && `${id}-needs`, unread > 0 && `${id}-unread`].filter(Boolean).join(" ");
        const content = <>
          {phone && <Icon name={icon} />}
          <span id={meta ? `${id}-name` : undefined}>{label}</span>
          {needs > 0 && <span className="hb-tab-count attention" id={`${id}-needs`}>{needs}<span className="sr-only"> {needs === 1 ? "needs" : "need"} you</span></span>}
          {unread > 0 && <span className="hb-tab-count" id={`${id}-unread`}>{unread}<span className="sr-only"> unread</span></span>}
        </>;
        const naming = { "aria-labelledby": meta ? `${id}-name` : undefined, "aria-describedby": meta || undefined };
        // Chat stays current in any hob's conversation, which NavLink cannot express.
        return to === "/"
          ? <Link key={to} to={to} className={chat ? "active" : ""} aria-current={chat ? "page" : undefined} {...naming}>{content}</Link>
          : <NavLink key={to} to={to} className={({ isActive }) => isActive || to === "/inbox" && approvalsRoute ? "active" : ""} {...naming}>{content}</NavLink>;
      })}
      {phone && <MoreTab name={userName} demo={!!state?.demo} onSearch={() => setCommandOpen(true)} />}
    </nav>
  );

  return (
    <PortraitSlots value={workshopPortraits(bots)}>
      <title>{title}</title>
      <div className={`hb${mobileDetail ? " hb-focused" : ""}${chat ? " hb-chat-workspace" : ""}`} data-theme={theme}>
        <a className="hb-skip" href="#hearth-main">Skip to content</a>
        {phone ? <WorkspaceHeader groups={groups} team={team} onGroupChange={setGroup} actionsRef={setTopActions}>
          <PhoneChips bots={bots} coordinator={coordinator} state={state} approvals={teamApprovals} work={work} inbox={summary} threads={threads}
            currentBot={home ? coordinator?.id : chatBot} currentThread={threadRoute?.params.threadId} />
        </WorkspaceHeader> : (
          <header className="hb-header">
            <div className="hb-brand">
              <HomeWordmark />
              <WorkspaceIdentity groups={groups} team={team} onGroupChange={setGroup}/>
            </div>
            {sectionNav}
            <button type="button" className="hb-search" aria-haspopup="dialog" aria-keyshortcuts="Meta+K Control+K" title={`Jump to job, hob or file (${applePlatform() ? "⌘K" : "Ctrl K"})`} onClick={() => setCommandOpen(true)}>
              <Icon name="search" size={14}/><span>Jump to job, hob or file</span><kbd aria-hidden="true">{applePlatform() ? "⌘K" : "Ctrl K"}</kbd>
            </button>
            {docking && <button type="button" className="hb-dock-toggle" aria-pressed={dock} aria-keyshortcuts="Meta+J Control+J" onClick={() => setDock(open => !open)}>
              <Icon name="chat" size={14}/><span>Chat</span><kbd aria-hidden="true">{applePlatform() ? "⌘J" : "Ctrl J"}</kbd>
            </button>}
            <AccountMenu name={userName} demo={!!state?.demo} groups={groups} team={team} onGroupChange={setGroup}/>
          </header>
        )}
        <div className={`hb-layout${wide ? " wide" : ""}`}>
          {!phone && !wide && <aside className="hb-channels">
            <nav className="hb-channel-list" aria-label="Conversations">
              <div className="hb-channel-group" role="group" aria-labelledby={`${navIds}-hobs`}>
                <div className="hb-eyebrow" id={`${navIds}-hobs`}>Hobs</div>
                {[...(coordinator ? [coordinator] : []), ...bots.filter(b => b.id !== coordinator?.id)].map(b => {
                  const isCoordinator = b.id === coordinator?.id;
                  const active = chatBot === b.id || isCoordinator && home;
                  const status = hobStatus(b, state, teamApprovals, sessions, work);
                  const requests = hobRequests(summary, sessions, b.id);
                  const tone = status === "Working" ? "working" : status === "Needs you" ? "attention" : "";
                  // A working lead names how many hobs hold work it handed out and that is still open.
                  const helping = isCoordinator && status === "Working"
                    ? new Set(work.filter(i => i.sender === `bot:${b.id}` && i.recipient !== b.id && !closedWork.has(i.status)).map(i => i.recipient)).size : 0;
                  const line = helping ? `coordinating ${helping} ${helping === 1 ? "hob" : "hobs"}` : status.toLowerCase();
                  const trailing = requests > 0 ? `, ${requests} ${requests === 1 ? "request" : "requests"}` : isCoordinator ? ", lead" : "";
                  // A working hob's fresh report sits under its name; the link's name stays the hob and its state.
                  const report = status === "Working" ? progressForHob(state?.progress, b.id) : undefined;
                  const view = report && progressView(report, serverNow(state));
                  const progress = view && !view.stale ? view : undefined;
                  const reported = progress && `${navIds}-${b.id}-progress`;
                  return (
                    <Link to={isCoordinator ? "/" : `/bots/${encodeURIComponent(b.id)}`} className={[active && "active", tone].filter(Boolean).join(" ")} key={b.id} aria-current={active ? "page" : undefined}
                      aria-label={`${b.display_name || b.id}, ${line}${trailing}`} aria-describedby={reported}>
                      <span className={`hb-ring ${tone}`} aria-hidden="true"><Portrait bot={b.id} size={28} /></span>
                      {progress ? <span className="hb-channel-text">
                        <span className="hb-channel-name">{b.display_name || b.id}</span>
                        <span className="hb-channel-status" id={reported}><span className="sr-only">Working · </span><bdi>{progress.step}</bdi>{progress.percent !== undefined && <> <span className="hb-channel-percent">{progress.percent}%</span></>}</span>
                      </span> : <span className="hb-channel-name">{b.display_name || b.id}</span>}
                      {requests > 0 ? <span className="hb-count">{requests}</span> : isCoordinator && <span className="hb-channel-role">lead</span>}
                    </Link>
                  );
                })}
                {state && !state.demo && <NavLink to="/bots/new" className="hb-channel-link">Add agent</NavLink>}
              </div>
              {threads.length > 0 && <JobThreadRows threads={channelThreads(threads, serverNow(state))} current={threadRoute?.params.threadId} labelId={`${navIds}-threads`} />}
            </nav>
            {(pulse.warning || !!error || state?.prefs.checksPaused && !onSchedules) && <div className="hb-pulse">
              <b><Icon name="pulse" size={16} /> {error ? "Hearth status unavailable" : pulse.label}</b>
              <p>{pulse.time}</p>
              {state?.prefs.checksPaused && !onSchedules && <p>Automatic source checks paused. <Link to="/schedules">Resume on Schedules →</Link></p>}
              <Link to="/settings/delivery">Settings →</Link>
            </div>}
          </aside>}
          <main id="hearth-main" tabIndex={-1}>
            {error && <div className="hb-notice" role="alert">{state ? "Latest status unavailable. " : ""}{error} <Button onClick={retry}>Retry</Button></div>}
            {/* Phones have no rail heartbeat, so a pause is said here; Schedules already says it. */}
            {state?.prefs.checksPaused && !onSchedules && <p className="hb-notice hb-paused-note">Automatic source checks paused. <Link to="/schedules">Resume on Schedules →</Link></p>}
            {message && <div className="hb-receipt" role="status">{message}<button onClick={() => setMessage("")} aria-label="Dismiss message">×</button></div>}
            {!state ? (!error && <p className="hb-loading">Opening your workspace…</p>) : (
              <Context value={{ inbox: summary, work, state, bots, team, user, reload: load, setRoster: updateRoster, mutate, setMessage, coordinator, approvals: teamApprovals, taskRecords: approvals, debug, setDebug, showDailyBrief, setShowDailyBrief, threads, newJob, topActions }}>
                <MascotPortrait value={renderHearthPortrait}>
                <ApprovalDrawerProvider decideSample={(job, action) => mutate(`jobs/${encodeURIComponent(job)}`, { action })} announce={setMessage} botName={id => botName(bots, id)} quietSample={state.demo && !state.chatStarted}
                  threadPath={id => id === coordinator?.id ? "/" : `/bots/${encodeURIComponent(id)}`}>
                  {phone && chat && <NeedsYouBanner />}
                  <Routes>
                    <Route path="/" element={<Conversation ready={!!user} onChanged={loadContext} />} />
                    <Route path="/coordinator" element={<Navigate to="/" replace />} />
                    <Route path="/board" element={<Board dock={docking && dock} onDock={setDock} />} />
                    <Route path="/inbox" element={<Inbox />} />
                    <Route path="/inbox/:deliveryId" element={<Inbox />} />
                    <Route path="/hobs" element={<Team />} />
                    <Route path="/hobs/:botId" element={<HobProfile />} />
                    <Route path="/jobs/new" element={<LegacyAssignment />} />
                    <Route path="/jobs/:jobId" element={<JobDetail />} />
                    <Route path="/threads" element={<AllJobs />} />
                    <Route path="/threads/:threadId" element={<JobThreadView />} />
                    <Route path="/artifacts" element={<Library />} />
                    <Route path="/artifacts/:artifactId" element={<ArtifactView />} />
                    <Route path="/shared/:artifactId" element={<Shared />} />
                    <Route path="/schedules" element={<Schedules />} />
                    <Route path="/schedules/new" element={<GiveJob key={visit} />} />
                    <Route path="/schedules/monitor" element={<MonitorForm />} />
                    <Route path="/settings" element={<Navigate to="/settings/delivery" replace />} />
                    <Route path="/settings/delivery" element={<Settings />} />
                    <Route path="/settings/system" element={<SystemSettings />} />
                    <Route path="/bots/new" element={<NewBot hearth group={team} onCreated={loadContext} />} />
                    <Route path="/bots/:botId" element={<Conversation ready={!!user} onChanged={loadContext} />} />
                    <Route path="/approvals" element={<TaskApprovals />} />
                    <Route path="/approvals/:taskId" element={<TaskApprovals />} />
                    <Route path="/learned" element={<LearnedReviews />} />
                    <Route path="*" element={<NotFound />} />
                  </Routes>
                  {jobDraft && <NewJob initial={jobDraft} attempts={jobAttempts} onDraft={draft => { keptJob.current = draft; }} onClose={() => setJobDraft(undefined)} />}
                </ApprovalDrawerProvider>
                </MascotPortrait>
              </Context>
            )}
          </main>
        </div>
        {phone && sectionNav}
        {state && <CommandBar open={commandOpen} onClose={() => setCommandOpen(false)} bots={bots} coordinator={coordinator} demo={state.demo} onNewJob={newJob} />}
      </div>
    </PortraitSlots>
  );
}

function NotFound(){
  return <section className="hb-page hb-not-found" aria-labelledby="not-found-title">
    <div className="hb-card elevated">
      <span className="hb-eyebrow">Page not found</span>
      <h1 id="not-found-title">Nothing here</h1>
      <p>This address doesn’t match a page in your workshop. It may have moved, or the link may be mistyped.</p>
      <div className="hb-actions">
        <Link className="hb-btn primary" to="/"><Icon name="chat" size={16}/> Back to chat</Link>
        <Link className="hb-btn" to="/inbox"><Icon name="inbox" size={16}/> Back to Inbox</Link>
      </div>
    </div>
  </section>;
}

function LegacyAssignment(){
  const [params]=useSearchParams();const {bots}=useDesk();const bot=bots.find(b=>b.id===params.get("bot"));
  if(params.has("schedule"))return <Navigate to="/schedules/new" replace/>;
  return <Navigate to={bot?`/bots/${encodeURIComponent(bot.id)}`:"/"} replace/>;
}

function Conversation({ready,onChanged}:{ready:boolean;onChanged:()=>Promise<void>}){
  const {botId}=useParams();const {state,bots,coordinator,team,user,inbox,taskRecords,work,debug,showDailyBrief,threads,newJob,topActions}=useDesk();
  const {sessions}=useChatSessions();
  const [params,setParams]=useSearchParams();
  const id=botId||coordinator?.id;
  const bot=bots.find(b=>b.id===id);
  const {receipts,stale,reload}=useScheduleReceipts(bot?.id,user,!!(id&&sessions[id]?.busy));
  const wide=useTodayColumn();
  const [sheet,setSheet]=useState(false);
  const [refresh,setRefresh]=useState(0);
  const todayButton=useRef<HTMLButtonElement>(null);
  const main=!!bot&&bot.id===coordinator?.id;
  const column=main&&ready&&showDailyBrief&&wide;
  // The sheet only stands in for the column, so it goes when the column fits.
  useEffect(()=>{if(column)setSheet(false)},[column]);
  // A real lead offers first tasks it can carry out; the sample has its own example.
  const serverTools=useLoad(()=>main&&!state.demo?api.tools():Promise.resolve([]),[main,state.demo]).data;
  if(!bot)return <div className="hb-page"><h1>{ready?botId?"Conversation unavailable":"Meet your first hob":"Opening the conversation…"}</h1>{ready&&<Link className="hb-btn primary" to={botId?"/":"/bots/new"}>{botId?"Back to main chat":"Add a hob"}</Link>}</div>;
  const attached=state.artifacts?.find(a=>a.id===params.get("report")&&a.bot===bot.id&&(!team||a.team===team.id));
  const attachedVersion=attached?.versions.find(v=>v.number===Number(params.get("version")));
  const detach=()=>setParams(current=>{const next=new URLSearchParams(current);next.delete("report");next.delete("version");return next},{replace:true});
  const report=attached&&attachedVersion?{
    reference:{id:attached.id,version:attachedVersion.number},
    label:<div className="hb-chat-report"><Icon name="files" size={17}/><div><small>Asking about</small><Link to={`/artifacts/${encodeURIComponent(attached.id)}?version=${attachedVersion.number}`}>{attached.title}</Link><span> · v{attachedVersion.number}</span></div><button type="button" className="hb-icon-btn" onClick={detach} aria-label="Remove report context" title="Remove report context">×</button></div>,
  }:undefined;
  const publications:ConversationPresentation["publications"]=(state.deliveries||[]).filter(d=>(!team||d.team===team.id)&&(d.bot===id||main&&!!d.turn)).filter(d=>!!d.turn||!!d.artifact&&!d.archived).map(d=>{
    const artifact=state.artifacts?.find(a=>a.id===d.artifact),version=artifact?.versions.find(v=>v.number===d.version);
    const text=d.text||version?.text;
    return {id:d.id,at:Date.parse(d.date),node:<div className="msg hb-posted-message"><Portrait bot={d.bot} size={32}/><div className="grow"><div className="from">{botName(bots,d.bot)}<time dateTime={d.date}>{clock(Date.parse(d.date))}</time></div>{d.kind!=="reminder"&&<strong>{d.title}</strong>}{text&&(version?<ReportReading text={text} demo={state.demo}/>:<Markdown>{text}</Markdown>)}{artifact&&version&&<Files artifact={artifact} version={version.number}/>}</div></div>};
  });
  for(const receipt of receipts){
    publications.push({id:`schedule-${receipt.id}`,turn:receipt.turn_id,at:Date.parse(receipt.created_at),
      node:<ScheduleReceiptCard receipt={receipt} bot={bot.id} timezone={state.prefs.timezone} stale={stale} reload={reload}/>});
  }
  const liveReports=(state.deliveries||[]).flatMap(d=>{
    if(d.bot!==bot.id||!d.turn||!d.artifact||!d.version||(team&&d.team!==team.id))return [];
    const artifact=state.artifacts?.find(a=>a.id===d.artifact&&a.bot===bot.id&&a.team===d.team);
    return artifact?.versions.some(v=>v.number===d.version)?[{id:d.id,turn:d.turn,title:artifact.title,to:`/artifacts/${encodeURIComponent(artifact.id)}?version=${d.version}`}]:[];
  });
  const prompts=bots.flatMap(({id})=>sessions[id]?.ask ? [{...sessions[id].ask,bot:id}] : []);
  // The hob that is waiting shows what it waits on, in its own conversation.
  const name=bot.display_name||bot.id;
  const pending=[
    ...inbox.waiting.filter(j=>j.bot===bot.id).map(j=>{const thread=threads.find(t=>t.id===j.id),label=thread&&threadLabel(thread);return <PendingRequestCard key={`job:${j.id}`} bot={bot.id} name={name} job={j} approval={taskRecords.find(t=>t.id===j.task)} demo={state.demo} at={Date.parse(j.created)} context={label?`asks permission in ${label}`:undefined}/>}),
    ...inbox.otherApprovals.filter(a=>a.actor===`bot:${bot.id}`).map(a=><PendingRequestCard key={`task:${a.id}`} bot={bot.id} name={name} approval={a} at={Date.parse(a.createdAt||"")||Date.now()}/>),
  ];
  const catchUp=()=>setRefresh(value=>value+1);
  const today=(headingId?:string,onRefresh?:()=>void)=><TodayPanel key={JSON.stringify([user,team?.id])} state={state} bots={bots} team={team?.id} approvals={taskRecords} activity={work} prompts={prompts}
    lead={bot.id} refresh={refresh} onRefresh={onRefresh} headingId={headingId}/>;
  // The Today panel carries the decisions while it shows, so the header pill steps aside.
  const decisions=!column&&inbox.needsYou>0?<Link className="hb-decision-pill" to="/inbox?filter=needs">{inbox.needsYou} {inbox.needsYou===1?"decision":"decisions"} waiting</Link>:undefined;
  const closeSheet=()=>{setSheet(false);todayButton.current?.focus()};
  return <div className={`hb-conversation${column?" with-today":""}`}><BotRoom key={JSON.stringify([user,team?.id,bot.id])} conversationId={bot.id} onChanged={()=>void onChanged()} presentation={{main,onNewJob:text=>newJob({bot:main?"":bot.id,...(text&&{text})}),role:hobRole(bot),demo:state.demo,debug,example:main?state.chatExample:undefined,portrait:renderHearthPortrait,publications,report,
    taskRecords,liveJobs:{bots:bots.map(b=>b.id),reports:liveReports,progress:state.progress,now:serverNow(state)},pending:pending.length?pending:undefined,
    suggestions:main&&state.chatExample?[{label:"Try an example",text:state.chatExample}]
      :main&&!state.demo&&serverTools?startersFor(bot.tools,serverTools.map(t=>t.name)).slice(0,3).map(s=>({label:s.start,text:s.first,firstOnly:true})):undefined,you:personName(user),
    actionsSlot:topActions,
    headerActions:<>{decisions}{main&&(column?<CatchUpButton onClick={catchUp}/>
      :<button ref={todayButton} type="button" className="hb-btn hb-head-btn" aria-haspopup="dialog" aria-expanded={sheet} onClick={()=>setSheet(true)}>Today</button>)}</>,
  }}/>
  {column&&today()}
  {sheet&&!column&&<TodaySheet onClose={closeSheet}>{headingId=>today(headingId,catchUp)}</TodaySheet>}
  </div>;
}

export function Files({artifact,version,shared=false}:{artifact:Artifact;version:number;shared?:boolean}){
  const files=artifact.versions.find(v=>v.number===version)?.files||[];
  if(!files.length)return null;
  return <section className="hb-files"><h3>Attached files</h3>{files.map(f=><a key={f.format} href={`/v1/hearth/${shared?"shared":"artifacts"}/${encodeURIComponent(artifact.id)}/${version}/${encodeURIComponent(f.format)}`} download={f.name}><span className="hb-file-tag">{f.format.toUpperCase()}</span><span><b>{f.name}</b><small>{fileKilobytes(f.size)} KB</small></span><strong>Download <Icon name="download" size={15}/></strong></a>)}</section>;
}
/** Download chips for a version's files: the type as a tag, then the file name. */
function FileChips({artifact,version}:{artifact:Artifact;version:number}){
  const files=artifact.versions.find(v=>v.number===version)?.files||[];
  if(!files.length)return null;
  return <ul className="hb-file-chips" aria-label="Attached files">{files.map(f=><li key={f.format}>
    <a className="hb-file-chip" href={`/v1/hearth/artifacts/${encodeURIComponent(artifact.id)}/${version}/${encodeURIComponent(f.format)}`} download={f.name}>
      <span className={`hb-file-type ${f.format.toLowerCase()}`}>{f.format.toUpperCase()}</span><span className="hb-file-name">{f.name}</span><span className="hb-file-size">{fileKilobytes(f.size)} KB</span><span className="sr-only">, download</span>
    </a></li>)}</ul>;
}

/** A request waiting on the person: the same label, words and actions for a job's request and a task approval. */
function NeedsCard({bot,name,when,heading,title,detail,children}:{bot:string;name:string;when?:string;heading:string;title:string;detail?:string;children:ReactNode}){
  return <article className="hb-needs-card" aria-labelledby={heading}>
    <div className="hb-needs-head"><Portrait bot={bot} size={32}/><div className="grow"><div className="hb-needs-eyebrow"><span>{needsYouLabel(name)}</span>{when&&<time dateTime={when}>{listTime(when)}</time>}</div><h3 id={heading}>{title}</h3></div></div>
    {detail&&<p>{detail}</p>}
    <div className="hb-needs-actions">{children}</div>
  </article>;
}

function Inbox(){
  const {state,bots,inbox,mutate,setMessage,taskRecords}=useDesk();const {deliveryId}=useParams();const [query,setQuery]=useSearchParams();const navigate=useNavigate();
  const reader=useRef<HTMLElement>(null);const versionBadge=useRef<HTMLSpanElement>(null);
  const {sessions}=useChatSessions();
  const {entries,waiting,otherApprovals:visibleOther,prompts,unread,needsYou:questions}=inbox;
  const filter=query.get("filter")||"all";
  // Group before filtering, so a group looks the same on every tab.
  const items=groupDeliveries(entries.filter(d=>filter==="archived"?d.archived:!d.archived)).filter(group=>filter!=="unread"||group.versions.some(d=>!d.read));
  const selected=deliveryId?entries.find(d=>d.id===deliveryId):filter==="needs"?undefined:items[0]?.latest;
  const selectedGroup=selected?groupDeliveries(entries.filter(d=>d.archived===selected.archived)).find(group=>group.versions.some(d=>d.id===selected.id)):undefined;
  // Reading the latest version reads the ones it replaces.
  // One request updates every version, so a group is never left half changed.
  const update=async(versions:Delivery[],value:{read?:boolean;archived?:boolean})=>{const request=deliveryUpdate(versions,value);if(!request)return true;try{await mutate(`deliveries/${request.id}`,request.body);return true}catch(e){setMessage((e as Error).message);return false}};
  const open=(d:Delivery,versions:Delivery[]=[d])=>{navigate(`/inbox/${d.id}${filter!=="all"?`?filter=${filter}`:""}`);void update(versions.filter(v=>!v.read),{read:true})};
  const artifact=(state.artifacts||[]).find(a=>a.id===selected?.artifact),v=artifact?.versions.find(a=>a.number===selected?.version);
  const reportText=v?.text||selected?.text||"";
  const reportSections=v?readReportSections(reportText,state.demo):undefined;
  const reportLink=artifact&&v?`/artifacts/${artifact.id}?version=${v.number}`:undefined;
  const chooseFilter=(key:string)=>deliveryId?navigate(`/inbox?filter=${key}`):setQuery(key==="all"?{}:{filter:key});
  const pulse=pulseStatus(state);
  useEffect(()=>{if(deliveryId){if(matchMedia("(max-width: 660px)").matches)window.scrollTo(0,0);reader.current?.focus({preventScroll:true})}},[deliveryId]);
  const shown=selectedGroup?.versions??(selected?[selected]:[]);
  const groupRead=shown.every(d=>d.read);
  // Hold the controls while an update is in flight, so clicks don't repeat it.
  const [updating,startUpdate]=useTransition();
  const [approving,startApprove]=useTransition();
  const updateGroup=(key:"read"|"archived",value:boolean)=>update(shown.filter(d=>d[key]!==value),{[key]:value});
  const archive=async () => {
    if(!selected||!await updateGroup("archived",!selected.archived))return;
    if(selected.archived)setMessage("Restored to your Inbox.");
    else{chooseFilter(filter);setMessage("Delivery archived. Saved files are still in Files.")}
  };
  // The Files page's own approve action, offered beside the report it approves.
  const approve=()=>startApprove(async()=>{
    if(!artifact||!v)return;
    // Approving removes the button that had focus, so focus moves to the badge that now says Approved.
    await approveVersion({approve:()=>mutate(`artifacts/${encodeURIComponent(artifact.id)}`,{action:"approve",expected:artifact.approved||0,version:v.number}),announce:setMessage,moveFocus:()=>versionBadge.current?.focus()},v.number);
  });
  const segments:[string,string][]=[["all","All"],["needs",`Needs you${questions?` · ${questions}`:""}`],["unread",`Unread${unread?` · ${unread}`:""}`]];
  const kind=selected&&deliveryKind(selected);
  const author=selected&&botName(bots,selected.bot);
  return <div className={`hb-inbox ${deliveryId?"selected":""}`}>
    <section className="hb-inbox-list" aria-label="Inbox">
      <div className="hb-inbox-head">
        <h1>Inbox</h1>
        <div className="hb-segments" role="group" aria-label="Filter">
          {segments.map(([key,label])=><button type="button" key={key} aria-pressed={filter===key} onClick={()=>chooseFilter(key)}>{label}</button>)}
        </div>
        <button type="button" className="hb-archived" aria-pressed={filter==="archived"} title={filter==="archived"?"Show all deliveries":"Show archived deliveries"} onClick={()=>chooseFilter(filter==="archived"?"all":"archived")}><Icon name="archive" size={16}/><span>Archived</span></button>
      </div>
      {(filter==="all"||filter==="needs")&&(waiting.length+visibleOther.length+prompts.length>0)&&<div className="hb-needs-list">
        {waiting.map(j=>{
          const name=botName(bots,j.bot);
          const approval=taskRecords.find(t=>t.id===j.task),copy=requestCopy({name,job:j,approval,demo:state.demo}),heading=`needs-${j.id}`;
          return <NeedsCard key={j.id} bot={j.bot} name={name} when={j.created} heading={heading} title={copy.heading} detail={copy.detail}>
            <RequestActions bot={j.bot} name={name} job={j} approval={approval} demo={state.demo} describedBy={heading} fallback={`/jobs/${encodeURIComponent(j.id)}`}/>
          </NeedsCard>;
        })}
        {visibleOther.map(a=>{
          const bot=a.actor.replace(/^bot:/,""),name=botName(bots,bot),copy=requestCopy({name,approval:a}),heading=`needs-${a.id}`;
          return <NeedsCard key={a.id} bot={bot} name={name} when={a.createdAt} heading={heading} title={copy.heading} detail={copy.detail}>
            <RequestActions bot={bot} name={name} approval={a} task={a.id} describedBy={heading} fallback={`/approvals/${encodeURIComponent(a.id)}`}/>
          </NeedsCard>;
        })}
        {prompts.map(b=><NeedsCard key={b.id} bot={b.id} name={b.display_name||b.id} heading={`needs-chat-${b.id}`} title={sessions[b.id].ask?.reason||"A conversation needs your answer"}>
          <Link className="hb-btn primary sm" to={`/bots/${encodeURIComponent(b.id)}`} aria-describedby={`needs-chat-${b.id}`}>Open conversation</Link>
        </NeedsCard>)}
      </div>}
      {filter!=="needs"&&items.map(({latest:d,versions,label},i)=>{
        const group=filter==="archived"?"Archived":isToday(d.date)?"Today":new Date(d.date).toLocaleDateString([], {month:"short",day:"numeric"});
        const previous=items[i-1]?.latest;
        const newGroup=!previous||filter!=="archived"&&new Date(previous.date).toDateString()!==new Date(d.date).toDateString();
        const report=state.artifacts?.find(a=>a.id===d.artifact)?.versions.find(ver=>ver.number===d.version);
        const sections=report?readReportSections(report.text,state.demo):undefined;
        const summary=excerpt(d.text||sections?.findings||report?.text||"");
        const current=versions.some(version=>version.id===selected?.id);
        const fresh=versions.some(version=>!version.read);
        return <div key={d.id}>{newGroup&&<div className="hb-inbox-group"><span>{group}</span></div>}
          <button type="button" className={`hb-inbox-row${current?" on":""}${fresh?" unread":""}`} aria-current={current?"true":undefined} onClick={()=>open(d,versions)}>
            {fresh?<span className="hb-dot" role="img" aria-label="Unread"/>:<span className="hb-dot-space" aria-hidden="true"/>}
            <span className="hb-row-tile" aria-hidden="true">{deliveryTag(report?.files)}</span>
            <span className="hb-row-main">
              <span className="hb-row-top"><strong>{label}</strong><time dateTime={d.date}>{listTime(d.date)}</time></span>
              <span className="hb-row-summary">{botName(bots,d.bot)}{summary&&<> · {summary}</>}</span>
            </span>
          </button></div>;
      })}
      {(filter==="needs"?!questions:!items.length)&&<p className="hb-empty">{filter==="archived"?"No archived items.":filter==="all"?"Your first delivery belongs here.":"Nothing in this view."}</p>}
      <div className="hb-mobile-health"><Icon name="pulse" size={16}/> {pulse.label} <small>{pulse.time}{state.demo?" · Sample workshop":""}</small></div>
    </section>
    <section className="hb-reader" aria-label="Delivery" tabIndex={-1} ref={reader}>
      {!selected||!kind?<div className="hb-empty"><h2>Updates from your hobs</h2><p>Open a delivery or return to your main conversation.</p><Link className="hb-btn primary" to="/">Back to main chat</Link></div>:<>
        <div className="hb-readerbar">
          <Link className="hb-mobile-return" aria-label="Back to Inbox" to={`/inbox${filter!=="all"?`?filter=${filter}`:""}`}><Icon name="back" size={16}/> Inbox</Link>
          <div className="hb-reader-byline">
            <Portrait bot={selected.bot} size={28}/>
            <span className="grow"><span className="hb-reader-who"><strong>{author}</strong> {kind.verb}</span><time dateTime={selected.date}>{isToday(selected.date)?listTime(selected.date):date(selected.date)}</time></span>
            {reportSections?.sample&&<span className="hb-badge">Sample report</span>}
          </div>
          <div className="hb-reader-tools">
            {v&&<span className="hb-version-chip" ref={versionBadge} tabIndex={-1}>v{v.number}{artifact?.approved===v.number?" · Approved":""}</span>}
            {bots.some(b=>b.id===selected.bot)&&<Link className="hb-btn" to={artifact&&v&&artifact.bot===selected.bot?reportChatPath(artifact,v.number):`/bots/${encodeURIComponent(selected.bot)}`}>Ask {author}</Link>}
            {artifact&&v&&<Link className="hb-btn" to={`/artifacts/${encodeURIComponent(artifact.id)}?version=${v.number}&section=share`}>Share</Link>}
            {artifact&&v&&artifact.approved!==v.number&&<button type="button" className="hb-btn primary" disabled={approving} aria-busy={approving||undefined} onClick={approve}>{approving?"Approving…":"Approve version"}</button>}
            <button type="button" className="hb-icon-btn hb-reader-icon" aria-label={groupRead?"Mark unread":"Mark read"} title={groupRead?"Mark unread":"Mark read"} disabled={updating} onClick={()=>startUpdate(async()=>{await updateGroup("read",!groupRead)})}><Icon name="mail"/></button>
            <button type="button" className="hb-icon-btn hb-reader-icon" aria-label={selected.archived?"Restore to Inbox":"Archive"} title={selected.archived?"Restore to Inbox":"Archive"} disabled={updating} onClick={()=>startUpdate(archive)}><Icon name={selected.archived?"restore":"archive"}/></button>
          </div>
        </div>
        <div className="hb-paper-ground">
          <article className="hb-paper">
            <p className="hb-paper-eyebrow">{kind.label}</p>
            <h2>{selected.title}</h2>
            {selectedGroup && selectedGroup.versions.length > 1 && <details className="hb-delivery-versions" key={selectedGroup.latest.id}>
              <summary>All {selectedGroup.versions.length} versions</summary>
              <ol>{selectedGroup.versions.map((delivery,index)=><li key={delivery.id}><Link to={`/inbox/${encodeURIComponent(delivery.id)}${filter!=="all"?`?filter=${filter}`:""}`} aria-current={delivery.id===selected.id?"page":undefined} onClick={()=>{if(!delivery.read)void update([delivery],{read:true})}}>Version {selectedGroup.versions.length-index} · {date(delivery.date)}{index===0?" · Latest":""}</Link></li>)}</ol>
            </details>}
            <ReportReading key={selected.id} sections={reportSections} text={reportText} numbered/>
            {artifact&&v&&<FileChips artifact={artifact} version={v.number}/>}
            {(reportLink||selected.job)&&<footer className="hb-reader-actions">
              {reportLink&&<Link className="hb-reader-detail-link" to={reportLink}>Report details <Icon name="arrow" size={15}/></Link>}
              {!reportLink&&selected.job&&<Link className="hb-reader-detail-link" to={`/jobs/${selected.job}`}>View work record <Icon name="arrow" size={15}/></Link>}
            </footer>}
          </article>
        </div>
      </>}
    </section>
  </div>;
}

function HobProfile(){
  const {botId=""}=useParams();const {bots,state,mutate,reload,setRoster,setMessage,team}=useDesk();const b=bots.find(b=>b.id===botId);const navigate=useNavigate();const [text,setText]=useState(state.notes?.[botId]||"");
  // The write's own response updates the roster, so a list read that cannot complete leaves no stale switch or ghost hob.
  useEffect(()=>setText(state.notes?.[botId]||""),[botId,state.notes?.[botId]]);
  if(!b)return <p className="hb-empty">This hob is not in the selected workshop.</p>;
  return <div className="hb-page"><Link to="/hobs">← Your team</Link><div className="hb-byline hb-profile"><Portrait bot={b.id} size={75}/><div><h1>{b.display_name}</h1><p>{hobRole(b)}</p></div></div><div className="hb-actions"><Link className="hb-btn primary" to={`/bots/${encodeURIComponent(b.id)}`}>Chat with {b.display_name||b.id}</Link><Link className="hb-btn" to={`/schedules/monitor?bot=${b.id}`}>Add a monitor</Link></div><div className="hb-card stack"><h2>What {b.display_name} knows</h2><label htmlFor="hob-note">Standing notes</label><textarea id="hob-note" rows={4} maxLength={4000} value={text} onChange={e=>setText(e.target.value)}/><div><Button tone="primary" onClick={()=>void mutate("notes",{bot:b.id,team:team?.id||"",text}).then(()=>setMessage("Notes saved")).catch(e=>setMessage(e.message))}>Save notes</Button></div></div><HobManage bot={b} leadsTeam={team?.coordinator_bot_id===b.id?team.name:undefined} loadImpact={()=>api.botDeleteImpact(b.id)} onWorking={enabled=>setWorking(b,enabled,{updateBot:api.updateBot,reload,saved:bot=>setRoster(bots=>bots.map(x=>x.id===bot.id?bot:x)),setMessage})} onDelete={()=>removeHob(b,{deleteBot:api.deleteBot,reload,removed:()=>setRoster(bots=>bots.filter(x=>x.id!==b.id)),navigate,setMessage})}/><h2>Work history</h2><ul className="hb-joblist">{(state.jobs||[]).filter(j=>j.bot===b.id).map(j=><li key={j.id}><Link to={`/jobs/${j.id}`}>{j.title}</Link> <Badge state={j.state}/></li>)}</ul></div>;
}

function JobDetail(){
  const {jobId}=useParams();const {state,bots,mutate,setMessage,taskRecords}=useDesk();const j=state.jobs?.find(a=>a.id===jobId);
  if(!j)return <p className="hb-empty">Job not found.</p>;
  const name=botName(bots,j.bot),b=bots.find(b=>b.id===j.bot);
  const related=(state.jobs||[]).filter(other=>other.bot===j.bot);
  const act=(a:string)=>void mutate(`jobs/${j.id}`,{action:a}).catch(e=>setMessage(e.message));
  return <div className="hb-work-record"><nav className="hb-breadcrumb" aria-label="Breadcrumb"><Link to="/hobs"><Icon name="back" size={16}/> Your team</Link><span>/</span><span>{name}</span></nav>
    <header className="hb-job-person"><Portrait bot={j.bot} size={56}/><div><h2>{name}</h2><p>{b?hobRole(b):""}</p></div><Badge state={j.state}/><Link className="hb-btn" to={`/hobs/${j.bot}`}>Hob settings</Link></header>
    <div className="hb-job-layout"><aside className="hb-job-index"><div className="hb-eyebrow">{name}’s work</div>{related.map(other=><Link to={`/jobs/${other.id}`} key={other.id} aria-current={other.id===j.id?"page":undefined}><strong>{other.title}</strong><small>{labels[other.state]||other.state}</small></Link>)}<Link className="hb-text-btn" to={`/bots/${encodeURIComponent(j.bot)}`}>Open conversation <Icon name="arrow" size={15}/></Link></aside>
      <article className="hb-job-record"><h1>{j.title}</h1><p className="hb-job-meta">{j.origin?.startsWith("schedule:")?"Scheduled job":"Assignment"} · {date(j.created)}</p>
        <section className="hb-job-brief"><div className="hb-eyebrow">You · {clock(j.created)}</div><Markdown>{j.outcome.replace("[sample approval]","")}</Markdown></section>
        {j.error&&<p className="hb-notice" role="alert">{j.error}</p>}
        <details className="hb-job-details"><summary>View work so far</summary><ol className="hb-joblist"><li>{date(j.created)} · Assigned to {name}</li>{j.task&&<li>Execution record · {state.demo?"sample permission":<Link to={`/approvals/${j.task}`}>Open task evidence</Link>}</li>}<li>Latest status: {labels[j.state]||j.state}</li></ol></details>
        {j.state==="waiting"&&(isSampleRequest(j,state.demo)||j.task)&&(()=>{const approval=taskRecords.find(t=>t.id===j.task),copy=requestCopy({name,job:j,approval,demo:state.demo});return <div className="hb-job-permission"><h3 id="job-request">{copy.heading}</h3><p>{copy.detail}</p><RequestActions bot={j.bot} name={name} job={j} approval={approval} demo={state.demo} describedBy="job-request" fallback={`/approvals/${encodeURIComponent(j.task??"")}`}/></div>})()}
        {j.state==="uncertain"&&j.task&&<Link to={`/approvals/${j.task}`}>Inspect task recovery →</Link>}
        <div className="hb-actions">{j.delivery&&<Link className="hb-btn primary" to={`/inbox/${j.delivery}`}>Read delivery →</Link>}{(isActiveJob(j)||j.state==="waiting")&&<Button onClick={()=>{if(window.confirm("Stop this job? Work already performed cannot be undone."))act("cancel")}}>Stop job</Button>}{["failed","cancelled","denied"].includes(j.state)&&<Button onClick={()=>act("retry")}>Start again</Button>}{!state.demo&&<Link className="hb-btn" to={`/bots/${j.bot}`}>Message {name}</Link>}</div>
        {j.state==="delivered"&&<TeachOnce key={j.id} job={j} skillAvailable={!!state.canSaveSkill}/>}
      </article></div>
  </div>;
}
