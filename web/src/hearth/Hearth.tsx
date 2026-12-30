import { use, useEffect, useRef } from "react";
import { Link, Navigate, useLocation, useParams, useSearchParams } from "react-router-dom";
import { Markdown } from "../components/Markdown";
import { AppFrame } from "../frame/AppFrame";
import { DeskProvider, useDesk } from "../frame/DeskProvider";
import type { Page } from "../frame/page";
import { GatePage } from "../templates/gate-page";
import { Button } from "../ui/button";
import { date, labels } from "./model";
import { Icon } from "./Icon";
import { HobPortrait } from "./HobPortrait";
import { HobChat } from "./HobChat";
import { PutBackButton } from "../features/chat-panel";
import { Beside } from "../frame/beside";
import { TeachOnce } from "./TeachOnce";
import { botName, chatPath, clock, hobRole, isActiveJob, isSampleRequest, requestCopy } from "./presentation";
import { RequestActions } from "./ApprovalDrawer";
import "../ui/styles/tokens.css";
import "./workshop.css";
import "./styles/conversation.css";
import "./styles/drawer.css";
import "./styles/new-job.css";
import "./styles/schedule.css";
import "./styles/command-bar.css";
import "./styles/progress.css";
import "./styles/thread.css";
import "./styles/board.css";
import "./styles/phone.css";

export function Badge({state}:{state:string}) {return <span className={`hb-badge ${state}`}>{labels[state]||state}</span>}
export const Portrait = HobPortrait;
export function Hearth({ pages }: { pages: readonly Page[] }) {
  return <DeskProvider><AppFrame pages={pages}/></DeskProvider>;
}

export function NotFound() {
  return <GatePage title="Nothing here">
    <p>The link may be old or mistyped. Your work is safe.</p>
    <div className="hb-actions">
      <Link className="hb-btn primary" to="/">Go home</Link>
      <Link className="hb-btn" to="/artifacts">Look in Files</Link>
    </div>
  </GatePage>;
}

export function LegacyAssignment(){
  const [params]=useSearchParams();const {bots}=useDesk();const bot=bots.find(b=>b.id===params.get("bot"));
  if(params.has("schedule"))return <Navigate to="/schedules/new" replace/>;
  return <Navigate to={bot?`/bots/${encodeURIComponent(bot.id)}`:"/"} replace/>;
}

export function Conversation(){
  const {botId}=useParams();const {bots,user,inbox,topActions,team,coordinator}=useDesk();
  const ready=!!user;
  const [,setParams]=useSearchParams();
  const location=useLocation();const beside=use(Beside);
  // Set when this page was opened from the panel.
  const from=(location.state as {panelFrom?:string}|null)?.panelFrom;
  const bot=bots.find(b=>b.id===botId);
  // Which workshop this conversation was last seen in.
  const seen=useRef<{bot?:string;team?:string}>({});
  useEffect(()=>{if(bot)seen.current={bot:bot.id,team:team?.id}},[bot?.id,team?.id]);
  if(!bot&&ready&&seen.current.bot===botId&&seen.current.team!==team?.id)return <Navigate to={chatPath(coordinator?.id)} replace/>;
  if(!bot)return <div className="hb-page"><h1>{ready?"Conversation unavailable":"Opening the conversation…"}</h1>{ready&&<Link className="hb-btn primary" to="/">Back to Home</Link>}</div>;
  const detach=()=>setParams(current=>{const next=new URLSearchParams(current);next.delete("report");next.delete("version");return next},{replace:true,state:location.state});
  const decisions=inbox.needsYou>0?<Link className="hb-decision-pill" to="/">{inbox.needsYou} {inbox.needsYou===1?"decision":"decisions"} waiting</Link>:undefined;
  return <div className="hb-conversation"><HobChat bot={bot} onDetach={detach} actionsSlot={topActions}
    headerActions={<>{decisions}{beside&&from&&<PutBackButton onClick={()=>beside.putBack(from,bot.id)}/>}</>}/></div>;
}

export function JobDetail(){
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
