import { use, useEffect, useRef } from "react";
import { Link, Navigate, useLocation, useParams, useSearchParams } from "react-router-dom";
import { AppFrame } from "../frame/AppFrame";
import { DeskProvider, useDesk } from "../frame/DeskProvider";
import type { Page } from "../frame/page";
import { GatePage } from "../templates/gate-page";
import { labels } from "./model";
import { HobPortrait } from "./HobPortrait";
import { HobChat } from "./HobChat";
import { PutBackButton } from "../features/chat-panel";
import { Beside } from "../frame/beside";
import { chatPath } from "./presentation";
import "../ui/styles/tokens.css";
import "./workshop.css";
import "./styles/conversation.css";
import "./styles/requests.css";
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
