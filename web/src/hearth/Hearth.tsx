import { createContext, useCallback, use, useEffect, useId, useRef, useState, useTransition, type ReactNode } from "react";
import { Link, Navigate, NavLink, Route, Routes, useMatch, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { api, type Bot, type Group, type InboxItem, type TaskApproval } from "../api";
import { Markdown } from "../components/Markdown";
import { useChatSessions } from "../components/ChatSessions";
import { MascotPortrait } from "../components/Mascot";
import { BotRoom, messageClock } from "../routes/BotRoom";
import { NewBot } from "../routes/NewBot";
import { TaskApprovals } from "../routes/TaskApprovals";
import { LearnedReviews } from "../routes/LearnedReviews";
import { ArtifactView, Library, Shared } from "./library";
import { GiveJob, Schedules, Settings, MonitorForm } from "./forms";
import { date, hearthApi, inQuietHours, labels, reportChatPath, type Artifact, type Delivery, type Snapshot } from "./model";
import { Icon, type IconName } from "./Icon";
import { ReportReading, readReportSections } from "./ReportReading";
import { HobPortrait, PortraitSlots, workshopPortraits } from "./HobPortrait";
import { ScheduleReceiptCard, useScheduleReceipts } from "./ScheduleReceiptCard";
import type { ConversationPresentation } from "../routes/BotRoom";
import { CatchUpButton, TodayPanel, TodaySheet, useTodayColumn, useTodayPanelVisibility } from "./TodayPanel";
import { TeachOnce } from "./TeachOnce";
import { age, botName, deliveryUpdate, groupDeliveries, hobRole, hobStatus, inboxSummary, isActiveJob, isSampleRequest, requestCopy, type InboxSummary } from "./presentation";
import { ApprovalDrawerProvider, PendingRequestCard, RequestActions, TASK_DECIDED } from "./ApprovalDrawer";
import { usePhoneLayout, WorkspaceHeader } from "./WorkspaceHeader";
import { AccountMenu, HomeWordmark, personName, WorkspaceIdentity } from "./WorkspaceIdentity";
import { useHearthTheme } from "./hearthTheme";
import "./workshop.css";
import "./styles/today.css";
import "./styles/drawer.css";

interface Desk { inbox:InboxSummary; work:InboxItem[]; state:Snapshot; bots:Bot[]; team?:Group; user:string; reload:()=>Promise<void>; mutate:<T = unknown>(path:string,value:unknown)=>Promise<T>; setMessage:(value:string)=>void; coordinator?:Bot; approvals:TaskApproval[]; taskRecords:TaskApproval[]; debug:boolean; setDebug:(value:boolean)=>void; showDailyBrief:boolean; setShowDailyBrief:(value:boolean)=>void }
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
const clock = (value:string) => new Date(value).toLocaleTimeString([], {hour:"numeric",minute:"2-digit"});
function isToday(value:string) {return new Date(value).toDateString() === new Date().toDateString()}
const closedWork = new Set(["done", "failed", "cancelled"]);
const applePlatform = () => typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform);
function excerpt(text:string) {
  const plain=text.replace(/\[([^\]]+)\]\([^)]*\)/g,"$1").replace(/[*_`>#]/g,"").trim().split(/\n\s*\n/)[0].replace(/^[ \t]*[-+] /gm,"").replace(/\s*\n\s*/g," · ");
  return plain.length>102?plain.slice(0,100).replace(/\s+\S*$/,"…"):plain;
}
export function Button({children,onClick,tone="",pressed}:{children:ReactNode;onClick:()=>void;tone?:string;pressed?:boolean}){return <button className={`hb-btn ${tone}`} type="button" aria-pressed={pressed} onClick={onClick}>{children}</button>}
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
  const [groups, setGroups] = useState<Group[]>([]);
  const [user, setUser] = useState("");
  const [group, setGroup] = useState("");
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const seen = useRef<Set<string> | null>(null);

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
    try {
      const [bots, teams, session] = await Promise.all([api.listBots(), api.listGroups(), api.session()]);
      setRoster(bots);
      setGroups(teams);
      setUser(session.user_id);
    } catch (e) {
      setError((e as Error).message);
    }
  }, []);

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
  // Layout follows the route <Routes> renders: useMatch decodes the path and matches it as the routes below do.
  const home = !!useMatch("/");
  const botRoute = useMatch("/bots/:botId"), newBot = !!useMatch("/bots/new");
  const chatBot = newBot ? undefined : botRoute?.params.botId;
  const chat = home || !!chatBot;
  const details = [useMatch("/inbox/:deliveryId"), useMatch("/artifacts/:artifactId"), useMatch("/hobs/:botId"), useMatch("/jobs/:jobId")];
  const mobileDetail = details.some(Boolean);
  const pulse = pulseStatus(state);
  const phone = usePhoneLayout();
  const { theme } = useHearthTheme();
  const navIds = useId();
  // Desktop sections sit in the header; phones keep their bottom tab bar, with Settings in it.
  const sections: { to: string; icon: IconName; label: string }[] = phone ? [
    { to: "/", icon: "chat", label: "Chat" },
    { to: "/hobs", icon: "hobs", label: "Hobs" },
    { to: "/inbox", icon: "inbox", label: "Inbox" },
    { to: "/artifacts", icon: "files", label: "Files" },
    { to: "/settings/delivery", icon: "settings", label: "Settings" },
  ] : [
    { to: "/", icon: "chat", label: "Chat" },
    { to: "/inbox", icon: "inbox", label: "Inbox" },
    { to: "/schedules", icon: "clock", label: "Schedules" },
    { to: "/artifacts", icon: "files", label: "Files" },
    { to: "/hobs", icon: "hobs", label: "Hobs" },
  ];
  const sectionNav = (
    <nav className={phone ? "hb-tabbar" : "hb-tabs"} aria-label="Sections">
      {sections.map(({ to, icon, label }, index) => {
        // Counts describe the link, so its name stays the section's name.
        const needs = to === "/hobs" ? summary.needsYou : 0;
        const unread = to === "/inbox" ? summary.unread : 0;
        const id = `${navIds}-${index}`, described = needs > 0 || unread > 0;
        const content = <>
          {phone && <Icon name={icon} />}
          <span id={described ? `${id}-name` : undefined}>{label}</span>
          {needs > 0 && <span className="hb-tab-count attention" id={`${id}-meta`}>{needs}<span className="sr-only"> {needs === 1 ? "needs" : "need"} you</span></span>}
          {unread > 0 && <span className="hb-tab-count" id={`${id}-meta`}>{unread}<span className="sr-only"> unread</span></span>}
        </>;
        const naming = { "aria-labelledby": described ? `${id}-name` : undefined, "aria-describedby": described ? `${id}-meta` : undefined };
        // Chat stays current in any hob's conversation, which NavLink cannot express.
        return to === "/"
          ? <Link key={to} to={to} className={chat ? "active" : ""} aria-current={chat ? "page" : undefined} {...naming}>{content}</Link>
          : <NavLink key={to} to={to} className={({ isActive }) => isActive ? "active" : ""} {...naming}>{content}</NavLink>;
      })}
    </nav>
  );

  return (
    <PortraitSlots value={workshopPortraits(bots)}>
      <div className={`hb${mobileDetail ? " hb-focused" : ""}${chat ? " hb-chat-workspace" : ""}`} data-theme={theme}>
        <a className="hb-skip" href="#hearth-main">Skip to content</a>
        {phone ? <WorkspaceHeader groups={groups} team={team} user={user} demo={!!state?.demo} onGroupChange={setGroup}/> : (
          <header className="hb-header">
            <div className="hb-brand">
              <HomeWordmark />
              <WorkspaceIdentity groups={groups} team={team} onGroupChange={setGroup}/>
            </div>
            {sectionNav}
            <button type="button" className="hb-search" aria-disabled="true">
              <Icon name="search" size={14}/><span>Jump to job, hob or file</span><kbd aria-hidden="true">{applePlatform() ? "⌘K" : "Ctrl K"}</kbd>
            </button>
            <AccountMenu user={user} demo={!!state?.demo} groups={groups} team={team} onGroupChange={setGroup}/>
          </header>
        )}
        <div className="hb-layout">
          {!phone && <aside className="hb-channels">
            <nav className="hb-channel-list" aria-label="Conversations">
              <div className="hb-channel-group" role="group" aria-labelledby={`${navIds}-hobs`}>
                <div className="hb-eyebrow" id={`${navIds}-hobs`}>Hobs</div>
                {[...(coordinator ? [coordinator] : []), ...bots.filter(b => b.id !== coordinator?.id)].map(b => {
                  const isCoordinator = b.id === coordinator?.id;
                  const active = chatBot === b.id || isCoordinator && home;
                  const status = hobStatus(b, state, teamApprovals, sessions, work);
                  const requests = summary.waiting.filter(j => j.bot === b.id).length
                    + summary.otherApprovals.filter(a => a.actor === `bot:${b.id}`).length + (sessions[b.id]?.ask ? 1 : 0);
                  const tone = status === "Working" ? "working" : status === "Needs you" ? "attention" : "";
                  // A working lead names how many hobs hold work it handed out and that is still open.
                  const helping = isCoordinator && status === "Working"
                    ? new Set(work.filter(i => i.sender === `bot:${b.id}` && i.recipient !== b.id && !closedWork.has(i.status)).map(i => i.recipient)).size : 0;
                  const line = helping ? `coordinating ${helping} ${helping === 1 ? "hob" : "hobs"}` : status.toLowerCase();
                  const trailing = requests > 0 ? `, ${requests} ${requests === 1 ? "request" : "requests"}` : isCoordinator ? ", lead" : "";
                  return (
                    <Link to={isCoordinator ? "/" : `/bots/${encodeURIComponent(b.id)}`} className={[active && "active", tone].filter(Boolean).join(" ")} key={b.id} aria-current={active ? "page" : undefined}
                      aria-label={`${b.display_name || b.id}, ${line}${trailing}`}>
                      <span className={`hb-ring ${tone}`} aria-hidden="true"><Portrait bot={b.id} size={28} /></span>
                      <span className="hb-channel-name">{b.display_name || b.id}</span>
                      {requests > 0 ? <span className="hb-count">{requests}</span> : isCoordinator && <span className="hb-channel-role">lead</span>}
                    </Link>
                  );
                })}
                {state && !state.demo && <NavLink to="/bots/new" className="hb-channel-link">Add agent</NavLink>}
              </div>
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
              <Context value={{ inbox: summary, work, state, bots, team, user, reload: load, mutate, setMessage, coordinator, approvals: teamApprovals, taskRecords: approvals, debug, setDebug, showDailyBrief, setShowDailyBrief }}>
                <MascotPortrait value={renderHearthPortrait}>
                <ApprovalDrawerProvider decideSample={(job, action) => mutate(`jobs/${encodeURIComponent(job)}`, { action })} announce={setMessage} botName={id => botName(bots, id)}>
                  <Routes>
                    <Route path="/" element={<Conversation ready={!!user} onChanged={loadContext} />} />
                    <Route path="/coordinator" element={<Navigate to="/" replace />} />
                    <Route path="/inbox" element={<Inbox />} />
                    <Route path="/inbox/:deliveryId" element={<Inbox />} />
                    <Route path="/hobs" element={<Hobs />} />
                    <Route path="/hobs/:botId" element={<HobProfile />} />
                    <Route path="/jobs/new" element={<LegacyAssignment />} />
                    <Route path="/jobs/:jobId" element={<JobDetail />} />
                    <Route path="/artifacts" element={<Library />} />
                    <Route path="/artifacts/:artifactId" element={<ArtifactView />} />
                    <Route path="/shared/:artifactId" element={<Shared />} />
                    <Route path="/schedules" element={<Schedules />} />
                    <Route path="/schedules/new" element={<GiveJob />} />
                    <Route path="/schedules/monitor" element={<MonitorForm />} />
                    <Route path="/settings" element={<Navigate to="/settings/delivery" replace />} />
                    <Route path="/settings/delivery" element={<Settings />} />
                    <Route path="/bots/new" element={<NewBot hearth group={team} onCreated={loadContext} />} />
                    <Route path="/bots/:botId" element={<Conversation ready={!!user} onChanged={loadContext} />} />
                    <Route path="/approvals" element={<TaskApprovals />} />
                    <Route path="/approvals/:taskId" element={<TaskApprovals />} />
                    <Route path="/learned" element={<LearnedReviews />} />
                    <Route path="*" element={<NotFound />} />
                  </Routes>
                </ApprovalDrawerProvider>
                </MascotPortrait>
              </Context>
            )}
          </main>
        </div>
        {phone && sectionNav}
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
  const {botId}=useParams();const {state,bots,coordinator,team,user,inbox,taskRecords,work,debug,showDailyBrief}=useDesk();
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
    return {id:d.id,at:Date.parse(d.date),node:<div className="msg hb-posted-message"><Portrait bot={d.bot} size={32}/><div className="grow"><div className="from">{botName(bots,d.bot)}<time dateTime={d.date}>{messageClock(Date.parse(d.date))}</time></div>{d.kind!=="reminder"&&<strong>{d.title}</strong>}{text&&(version?<ReportReading text={text} demo={state.demo}/>:<Markdown>{text}</Markdown>)}{artifact&&version&&<Files artifact={artifact} version={version.number}/>}</div></div>};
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
    ...inbox.waiting.filter(j=>j.bot===bot.id).map(j=><PendingRequestCard key={`job:${j.id}`} bot={bot.id} name={name} job={j} approval={taskRecords.find(t=>t.id===j.task)} demo={state.demo} at={Date.parse(j.created)}/>),
    ...inbox.otherApprovals.filter(a=>a.actor===`bot:${bot.id}`).map(a=><PendingRequestCard key={`task:${a.id}`} bot={bot.id} name={name} approval={a} at={Date.parse(a.createdAt||"")||Date.now()}/>),
  ];
  const catchUp=()=>setRefresh(value=>value+1);
  const today=(headingId?:string,onRefresh?:()=>void)=><TodayPanel key={JSON.stringify([user,team?.id])} state={state} bots={bots} team={team?.id} approvals={taskRecords} activity={work} prompts={prompts}
    lead={bot.id} refresh={refresh} onRefresh={onRefresh} headingId={headingId}/>;
  // The Today panel carries the decisions while it shows, so the header pill steps aside.
  const decisions=!column&&inbox.needsYou>0?<Link className="hb-decision-pill" to="/inbox?filter=needs">{inbox.needsYou} {inbox.needsYou===1?"decision":"decisions"} waiting</Link>:undefined;
  const closeSheet=()=>{setSheet(false);todayButton.current?.focus()};
  return <div className={`hb-conversation${column?" with-today":""}`}><BotRoom key={JSON.stringify([user,team?.id,bot.id])} conversationId={bot.id} onChanged={()=>void onChanged()} presentation={{main,role:hobRole(bot),demo:state.demo,debug,example:main?state.chatExample:undefined,portrait:renderHearthPortrait,publications,report,
    taskRecords,liveJobs:{bots:bots.map(b=>b.id),reports:liveReports},pending:pending.length?pending:undefined,
    suggestions:main&&state.chatExample?[{label:"Try an example",text:state.chatExample}]:undefined,you:personName(user),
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
  return <section className="hb-files"><h3>Attached files</h3>{files.map(f=><a key={f.format} href={`/v1/hearth/${shared?"shared":"artifacts"}/${encodeURIComponent(artifact.id)}/${version}/${encodeURIComponent(f.format)}`} download={f.name}><span className="hb-file-tag">{f.format.toUpperCase()}</span><span><b>{f.name}</b><small>{Math.max(1,Math.ceil(f.size/1024))} KB</small></span><strong>Download <Icon name="download" size={15}/></strong></a>)}</section>;
}
function Inbox(){
  const {state,bots,inbox,mutate,setMessage,taskRecords}=useDesk();const {deliveryId}=useParams();const [query,setQuery]=useSearchParams();const navigate=useNavigate();
  const reader=useRef<HTMLElement>(null);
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
  const updateGroup=(key:"read"|"archived",value:boolean)=>update(shown.filter(d=>d[key]!==value),{[key]:value});
  const archive=async () => {
    if(!selected||!await updateGroup("archived",!selected.archived))return;
    if(selected.archived)setMessage("Restored to your Inbox.");
    else{chooseFilter(filter);setMessage("Delivery archived. Saved files are still in Files.")}
  };
  return <div className={`hb-inbox ${deliveryId?"selected":""}`}>
    <section className="hb-inbox-list" aria-label="Inbox">
      <div className="hb-list-head"><h1>Inbox</h1><div className="hb-filters">
        {[["all","All"],["unread",`Unread${unread?` · ${unread}`:""}`],["needs",`Needs you${questions?` · ${questions}`:""}`]].map(([key,label])=><button key={key} aria-pressed={filter===key} onClick={()=>chooseFilter(key)}>{label}</button>)}
        <button className="hb-filter-extra" aria-label={filter==="archived"?"Show all deliveries":"Show archived deliveries"} title={filter==="archived"?"Show all deliveries":"Show archived deliveries"} aria-pressed={filter==="archived"} onClick={()=>chooseFilter(filter==="archived"?"all":"archived")}><Icon name="archive" size={16}/></button>
      </div></div>
      {(filter==="all"||filter==="needs")&&<>{waiting.map(j=>{
        const name=botName(bots,j.bot);
        const approval=taskRecords.find(t=>t.id===j.task),copy=requestCopy({name,job:j,approval,demo:state.demo}),heading=`needs-${j.id}`;
        return <article key={j.id} className="hb-mail needs"><span className="hb-eyebrow"><span className="hb-needs-desktop">Needs you &nbsp;·&nbsp; {name} &nbsp;·&nbsp; {clock(j.created)}</span><span className="hb-needs-mobile">{name} · Needs you</span></span><h3 id={heading}>{copy.heading}</h3><p>{copy.detail}</p><RequestActions bot={j.bot} name={name} job={j} approval={approval} demo={state.demo} describedBy={heading} fallback={`/jobs/${encodeURIComponent(j.id)}`}/></article>;
      })}{visibleOther.map(a=>{
        const bot=a.actor.replace(/^bot:/,""),name=botName(bots,bot),copy=requestCopy({name,approval:a}),heading=`needs-${a.id}`;
        return <article key={a.id} className="hb-mail needs"><span className="hb-eyebrow">{name} · Needs you</span><h3 id={heading}>{copy.heading}</h3><p>{copy.detail}</p><RequestActions bot={bot} name={name} approval={a} task={a.id} describedBy={heading} fallback={`/approvals/${encodeURIComponent(a.id)}`}/></article>;
      })}</>}
      {(filter==="all"||filter==="needs")&&prompts.map(b=><article key={b.id} className="hb-mail needs"><span className="hb-eyebrow">{b.display_name||b.id} · Needs you</span><h3>{sessions[b.id].ask?.reason||"A conversation needs your answer"}</h3><Link className="hb-btn primary" to={`/bots/${encodeURIComponent(b.id)}`}>Open conversation <Icon name="arrow" size={15}/></Link></article>)}
      {filter!=="needs"&&items.map(({latest:d,versions,label},i)=>{
        const group=filter==="archived"?"Archived":isToday(d.date)?"Today · Recent deliveries":new Date(d.date).toLocaleDateString([], {month:"short",day:"numeric"});
        const previous=items[i-1]?.latest;
        const newGroup=!previous||filter!=="archived"&&new Date(previous.date).toDateString()!==new Date(d.date).toDateString();
        const report=state.artifacts?.find(a=>a.id===d.artifact)?.versions.find(ver=>ver.number===d.version);
        const sections=report?readReportSections(report.text,state.demo):undefined;
        const summary=excerpt(d.text||sections?.findings||report?.text||"");
        const formats=(report?.files||[]).map(f=>f.format.toUpperCase()).join(" · ");
        const current=versions.some(version=>version.id===selected?.id);
        return <div key={d.id}>{newGroup&&<div className="hb-mail-group">{group}</div>}
          <button type="button" className={`hb-mail hb-delivery ${current?"on":""}`} aria-current={current?"true":undefined} onClick={()=>open(d,versions)}>
            <small>{versions.some(version=>!version.read)&&<span className="hb-dot" aria-label="Unread"/>}{botName(bots,d.bot)} · {clock(d.date)}</small><strong>{label}</strong>{summary&&<span className="hb-mail-summary">{summary}</span>}
            <span className="hb-mail-meta">{d.artifact?`Report${formats?` · ${formats}`:""}`:d.kind==="reminder"?"Reminder":"Update"}<span className="hb-mobile-open">Open <Icon name="arrow" size={14}/></span></span>
          </button></div>;
      })}
      {(filter==="needs"?!questions:!items.length)&&<p className="hb-empty">{filter==="archived"?"No archived items.":filter==="all"?"Your first delivery belongs here.":"Nothing in this view."}</p>}
      <div className="hb-mobile-health"><Icon name="pulse" size={16}/> {pulse.label} <small>{pulse.time}{state.demo?" · Sample workshop":""}</small></div>
    </section>
    <section className="hb-reader" aria-label="Delivery" tabIndex={-1} ref={reader}>
      {!selected?<div className="hb-empty"><h2>Updates from your hobs</h2><p>Open a delivery or return to your main conversation.</p><Link className="hb-btn primary" to="/">Back to main chat</Link></div>:<>
        <div className="hb-readerbar">
          <Link className="hb-mobile-return" aria-label="Back to Inbox" to={`/inbox${filter!=="all"?`?filter=${filter}`:""}`}><Icon name="back" size={16}/> Inbox</Link>
          <span className="hb-reader-status">{artifact?"Saved to Files":selected.kind==="update"?"Agent update":"Job activity"}</span>
          <span className="hb-reader-status-mobile">{artifact&&<>Saved <Icon name="check" size={14}/></>}</span>
          <button type="button" className="hb-icon-btn" aria-label={groupRead?"Mark unread":"Mark read"} title={groupRead?"Mark unread":"Mark read"} disabled={updating} onClick={()=>startUpdate(async()=>{await updateGroup("read",!groupRead)})}><Icon name="mail"/></button>
          <button type="button" className="hb-icon-btn" aria-label={selected.archived?"Restore to Inbox":"Archive"} title={selected.archived?"Restore to Inbox":"Archive"} disabled={updating} onClick={()=>startUpdate(archive)}><Icon name={selected.archived?"restore":"archive"}/></button>
        </div>
        <article className="hb-paper">
          <h2>{selected.title}</h2>
          <div className="hb-byline hb-report-byline"><Portrait bot={selected.bot} size={28}/><strong>{botName(bots,selected.bot)}</strong><span aria-hidden="true">·</span><time dateTime={selected.date}>{isToday(selected.date)?`Today, ${clock(selected.date)}`:date(selected.date)}</time>{reportSections?.sample&&<span className="hb-badge">Sample report</span>}</div>
          {selectedGroup && selectedGroup.versions.length > 1 && <details className="hb-delivery-versions" key={selectedGroup.latest.id}>
            <summary>All {selectedGroup.versions.length} versions</summary>
            <ol>{selectedGroup.versions.map((delivery,index)=><li key={delivery.id}><Link to={`/inbox/${encodeURIComponent(delivery.id)}${filter!=="all"?`?filter=${filter}`:""}`} aria-current={delivery.id===selected.id?"page":undefined} onClick={()=>{if(!delivery.read)void update([delivery],{read:true})}}>Version {selectedGroup.versions.length-index} · {date(delivery.date)}{index===0?" · Latest":""}</Link></li>)}</ol>
          </details>}
          <ReportReading key={selected.id} sections={reportSections} text={reportText}/>
          {artifact&&v&&<Files artifact={artifact} version={v.number}/>}
          <footer className="hb-reader-actions">
            {bots.some(b=>b.id===selected.bot)&&<Link className="hb-btn" to={artifact&&v&&artifact.bot===selected.bot?reportChatPath(artifact,v.number):`/bots/${encodeURIComponent(selected.bot)}`}><Icon name="chat" size={17}/> Ask {botName(bots,selected.bot)}</Link>}
            {reportLink&&<Link className="hb-reader-detail-link" to={reportLink}>Report details <Icon name="arrow" size={15}/></Link>}
            {!reportLink&&selected.job&&<Link className="hb-reader-detail-link" to={`/jobs/${selected.job}`}>View work record <Icon name="arrow" size={15}/></Link>}
          </footer>
        </article>
      </>}
    </section>
  </div>;
}

function Hobs(){
  const {bots,state,approvals,work,inbox,taskRecords}=useDesk();const {sessions}=useChatSessions();const [params,setParams]=useSearchParams();
  const filter=params.get("filter")||"All";
  const people=bots.map(b=>{
    const jobs=(state.jobs||[]).filter(j=>j.bot===b.id);
    const request=jobs.find(j=>j.state==="waiting"),ask=request?undefined:inbox.otherApprovals.find(a=>a.actor===`bot:${b.id}`),review=request||ask?undefined:jobs.find(j=>j.state==="uncertain"),active=jobs.find(isActiveJob),latest=jobs[0];
    // Results come from this workshop's Inbox, which is where Read opens them.
    const delivery=inbox.entries.find(d=>d.bot===b.id&&!d.archived&&d.kind==="result");
    const status=hobStatus(b,state,approvals,sessions,work);
    return {b,request,ask,review,active,delivery,status,latest};
  });
  const rank=["Needs you","Working","Available","Off duty"];
  const visible=people.filter(p=>filter==="All"||p.status===filter).sort((a,b)=>rank.indexOf(a.status)-rank.indexOf(b.status));
  const count=people.filter(p=>p.status==="Needs you").length;
  const pulse=pulseStatus(state);
  return <div className="hb-page hb-roster-page">
    <h1>Your Hobs, at a glance.</h1><p>{count===1?"One needs you. The rest is in hand.":count>1?`${count} need your attention.`:"See what’s in progress and what’s ready to read."}</p>
    <div className="hb-roster-heading"><div><strong>Your Hobs</strong><span>{bots.length} {bots.length===1?"companion":"companions"}</span></div>
      <div className="hb-filters hb-roster-filters">{["All","Working","Needs you","Available"].map(v=><button key={v} disabled={v!=="All"&&!people.some(p=>p.status===v)} aria-pressed={v===filter} onClick={()=>setParams(v==="All"?{}:{filter:v})}>{v}{v!=="All"&&` · ${people.filter(p=>p.status===v).length}`}</button>)}</div>
      {!state.demo&&<Link className="hb-btn primary" to="/bots/new"><Icon name="plus" size={15}/> Add agent</Link>}</div>
    <div className="hb-cast">{visible.map(({b,request,ask,review,active,delivery,status,latest})=>{
      const name=b.display_name||b.id, job=request||active||review;
      return <article className={`hb-hob-row${request||ask||review?" needs":""}`} key={b.id}>
        <div className="hb-hob-main"><Link className="hb-hob-person" to={`/bots/${encodeURIComponent(b.id)}`}><Icon name="chevron" size={14}/><Portrait bot={b.id} size={38}/><span><strong>{name}</strong><small>{hobRole(b)}</small></span></Link>
          <Badge state={status==="Needs you"?"waiting":status==="Working"?"working":status}/><span className="hb-hob-activity">{ask&&!job?"Waiting for your approval to continue.":job?<Link to={`/jobs/${job.id}`}>{request?`Needs an answer to continue ${job.title.toLowerCase()}.`:job===review?`Check whether ${job.title.toLowerCase()} finished.`:job.title}</Link>:delivery?`Finished ${delivery.title.toLowerCase()}. Ready for another job.`:b.enabled?"Ready for another job.":"Currently off duty."}</span><small className="hb-hob-time">{latest?age(latest.created):""}</small></div>
        {request?(()=>{const approval=taskRecords.find(t=>t.id===request.task),copy=requestCopy({name,job:request,approval,demo:state.demo});return <div className="hb-hob-answer"><div><strong id={`request-${b.id}`}>{copy.heading}</strong><p>{copy.detail}</p></div><RequestActions bot={b.id} name={name} job={request} approval={approval} demo={state.demo} describedBy={`request-${b.id}`} fallback={`/jobs/${encodeURIComponent(request.id)}`}/></div>})():ask?(()=>{const copy=requestCopy({name,approval:ask});return <div className="hb-hob-answer"><div><strong id={`request-${b.id}`}>{copy.heading}</strong><p>{copy.detail}</p></div><RequestActions bot={b.id} name={name} approval={ask} task={ask.id} describedBy={`request-${b.id}`} fallback={`/approvals/${encodeURIComponent(ask.id)}`}/></div>})():review?<div className="hb-hob-answer"><div><strong>Outcome unclear</strong><p>Check what happened before running it again.</p></div><Link className="hb-btn" to={`/jobs/${encodeURIComponent(review.id)}`}>Review what happened <Icon name="arrow" size={15}/></Link></div>:null}{!request&&!ask&&(delivery?<div className="hb-hob-result"><Icon name="check" size={15}/><strong>{delivery.title}</strong><small>Delivered {clock(delivery.date)}</small><Link to={`/inbox/${delivery.id}`}>Read <Icon name="arrow" size={15}/></Link></div>:active?<div className="hb-hob-result only-mobile"><Link className="hb-btn" to={`/jobs/${active.id}`}>View work <Icon name="arrow" size={15}/></Link></div>:null)}
      </article>;
    })}{!visible.length&&<p className="hb-empty">{bots.length?"No hobs match this filter.":"There are no hobs in this workshop yet."}</p>}</div>
    <p className="hb-roster-status"><Icon name="pulse" size={16}/> {pulse.label} · {pulse.time.toLowerCase()}. Finished work goes to your Inbox.</p>
  </div>;
}

function HobProfile(){
  const {botId=""}=useParams();const {bots,state,mutate,setMessage,team}=useDesk();const b=bots.find(b=>b.id===botId);const [text,setText]=useState(state.notes?.[botId]||"");
  useEffect(()=>setText(state.notes?.[botId]||""),[botId,state.notes?.[botId]]);
  if(!b)return <p className="hb-empty">This hob is not in the selected workshop.</p>;
  return <div className="hb-page"><Link to="/hobs">← Your Hobs</Link><div className="hb-byline hb-profile"><Portrait bot={b.id} size={75}/><div><h1>{b.display_name}</h1><p>{hobRole(b)}</p></div></div><div className="hb-actions"><Link className="hb-btn primary" to={`/bots/${encodeURIComponent(b.id)}`}>Chat with {b.display_name||b.id}</Link><Link className="hb-btn" to={`/schedules/monitor?bot=${b.id}`}>Add a monitor</Link></div><div className="hb-card stack"><h2>What {b.display_name} knows</h2><label htmlFor="hob-note">Standing notes</label><textarea id="hob-note" rows={4} maxLength={4000} value={text} onChange={e=>setText(e.target.value)}/><div><Button tone="primary" onClick={()=>void mutate("notes",{bot:b.id,team:team?.id||"",text}).then(()=>setMessage("Notes saved")).catch(e=>setMessage(e.message))}>Save notes</Button></div></div><h2>Work history</h2><ul className="hb-joblist">{(state.jobs||[]).filter(j=>j.bot===b.id).map(j=><li key={j.id}><Link to={`/jobs/${j.id}`}>{j.title}</Link> <Badge state={j.state}/></li>)}</ul></div>;
}

function JobDetail(){
  const {jobId}=useParams();const {state,bots,mutate,setMessage,taskRecords}=useDesk();const j=state.jobs?.find(a=>a.id===jobId);
  if(!j)return <p className="hb-empty">Job not found.</p>;
  const name=botName(bots,j.bot),b=bots.find(b=>b.id===j.bot);
  const related=(state.jobs||[]).filter(other=>other.bot===j.bot);
  const act=(a:string)=>void mutate(`jobs/${j.id}`,{action:a}).catch(e=>setMessage(e.message));
  return <div className="hb-work-record"><nav className="hb-breadcrumb" aria-label="Breadcrumb"><Link to="/hobs"><Icon name="back" size={16}/> Your Hobs</Link><span>/</span><span>{name}</span></nav>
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
