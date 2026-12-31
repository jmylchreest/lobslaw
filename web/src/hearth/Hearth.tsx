import { use, useEffect, useRef, useState } from "react";
import { Link, Navigate, useLocation, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { api } from "../api";
import { AppFrame } from "../frame/AppFrame";
import { DeskProvider, useDesk } from "../frame/DeskProvider";
import type { Page } from "../frame/page";
import { GatePage } from "../templates/gate-page";
import { Button } from "../ui/button";
import { labels } from "./model";
import { HobPortrait } from "./HobPortrait";
import { HobChat } from "./HobChat";
import { PutBackButton } from "../features/chat-panel";
import { Beside } from "../frame/beside";
import { chatPath, hobRole } from "./presentation";
import { HobManage, removeHob, setWorking } from "./HobManage";
import "../ui/styles/tokens.css";
import "./workshop.css";
import "./styles/conversation.css";
import "./styles/drawer.css";
import "./styles/new-job.css";
import "./styles/team.css";
import "./styles/schedule.css";
import "./styles/command-bar.css";
import "./styles/progress.css";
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

export function HobProfile(){
  const {botId=""}=useParams();const {bots,state,mutate,reload,setRoster,setMessage,team}=useDesk();const b=bots.find(b=>b.id===botId);const navigate=useNavigate();const [text,setText]=useState(state.notes?.[botId]||"");
  // The write's own response updates the roster, so a list read that cannot complete leaves no stale switch or ghost hob.
  useEffect(()=>setText(state.notes?.[botId]||""),[botId,state.notes?.[botId]]);
  if(!b)return <p className="hb-empty">This hob is not in the selected workshop.</p>;
  return <div className="hb-page"><Link to="/hobs">← Your team</Link><div className="hb-byline hb-profile"><Portrait bot={b.id} size={75}/><div><h1>{b.display_name}</h1><p>{hobRole(b)}</p></div></div><div className="hb-actions"><Link className="hb-btn primary" to={`/bots/${encodeURIComponent(b.id)}`}>Chat with {b.display_name||b.id}</Link><Link className="hb-btn" to={`/schedules/monitor?bot=${b.id}`}>Add a monitor</Link></div><div className="hb-card stack"><h2>What {b.display_name} knows</h2><label htmlFor="hob-note">Standing notes</label><textarea id="hob-note" rows={4} maxLength={4000} value={text} onChange={e=>setText(e.target.value)}/><div><Button tone="primary" onClick={()=>void mutate("notes",{bot:b.id,team:team?.id||"",text}).then(()=>setMessage("Notes saved")).catch(e=>setMessage(e.message))}>Save notes</Button></div></div><HobManage bot={b} leadsTeam={team?.coordinator_bot_id===b.id?team.name:undefined} loadImpact={()=>api.botDeleteImpact(b.id)} onWorking={enabled=>setWorking(b,enabled,{updateBot:api.updateBot,reload,saved:bot=>setRoster(bots=>bots.map(x=>x.id===bot.id?bot:x)),setMessage})} onDelete={()=>removeHob(b,{deleteBot:api.deleteBot,reload,removed:()=>setRoster(bots=>bots.filter(x=>x.id!==b.id)),navigate,setMessage})}/><h2>Work history</h2><ul className="hb-joblist">{(state.jobs||[]).filter(j=>j.bot===b.id).map(j=><li key={j.id}><Link to={`/jobs/${j.id}`}>{j.title}</Link> <Badge state={j.state}/></li>)}</ul></div>;
}
