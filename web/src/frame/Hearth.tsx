import { use, useEffect, useRef, useState } from "react";
import { Link, Navigate, useLocation, useParams, useSearchParams } from "react-router-dom";
import { AppFrame } from "./AppFrame";
import { DeskProvider, useDesk } from "./DeskProvider";
import type { Page } from "./page";
import { GatePage } from "../templates/gate-page";
import { HobPortrait } from "../features/hob-portrait";
import { HobChat } from "./HobChat";
import { PutBackButton } from "../features/chat-panel";
import { Beside } from "./beside";
import { chatPath } from "../lib/presentation";
import "../ui/styles/tokens.css";
import "../ui/styles/base.css";
import "../ui/styles/conversation.css";
import "../ui/styles/requests.css";
import "./command-bar.css";
import "../ui/styles/progress.css";
import "./phone.css";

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
  const {botId}=useParams();const {bots,user,inbox,topActions,team,coordinator,reloadTeam}=useDesk();
  const ready=!!user;
  const [,setParams]=useSearchParams();
  const location=useLocation();const beside=use(Beside);
  // Set when this page was opened from the panel.
  const from=(location.state as {panelFrom?:string}|null)?.panelFrom;
  const bot=bots.find(b=>b.id===botId);
  const missing=!bot;
  const [checked,setChecked]=useState<{bot?:string;team?:string}>();
  useEffect(()=>{
    if(!missing){setChecked(undefined);return;}
    if(!ready)return;
    let current=true;
    void reloadTeam().then(()=>{if(current)setChecked({bot:botId,team:team?.id});});
    return()=>{current=false;};
  },[missing,ready,botId,team?.id,reloadTeam]);
  const opening=!ready||checked?.bot!==botId||checked?.team!==team?.id;
  // Which workshop this conversation was last seen in.
  const seen=useRef<{bot?:string;team?:string}>({});
  useEffect(()=>{if(bot)seen.current={bot:bot.id,team:team?.id}},[bot?.id,team?.id]);
  if(!bot&&ready&&seen.current.bot===botId&&seen.current.team!==team?.id)return <Navigate to={chatPath(coordinator?.id)} replace/>;
  if(!bot)return <div className="hb-page"><h1 tabIndex={-1}>{opening?"Opening the conversation…":"Conversation unavailable"}</h1>{!opening&&<Link className="hb-btn primary" to="/">Back to Home</Link>}</div>;
  const detach=()=>setParams(current=>{const next=new URLSearchParams(current);next.delete("report");next.delete("version");return next},{replace:true,state:location.state});
  const decisions=inbox.needsYou>0?<Link className="hb-decision-pill" to="/">{inbox.needsYou} {inbox.needsYou===1?"decision":"decisions"} waiting</Link>:undefined;
  return <div className="hb-conversation"><HobChat bot={bot} onDetach={detach} actionsSlot={topActions}
    headerActions={<>{decisions}{beside&&from&&<PutBackButton onClick={()=>beside.putBack(from,bot.id)}/>}</>}/></div>;
}
