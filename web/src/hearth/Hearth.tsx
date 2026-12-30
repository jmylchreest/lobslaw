import { useEffect, useRef, useState, useTransition, type ReactNode } from "react";
import { Link, Navigate, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { api } from "../api";
import { Markdown } from "../components/Markdown";
import { useChatSessions } from "../components/ChatSessions";
import { BotRoom } from "../routes/BotRoom";
import { useLoad } from "../components/ui";
import { startersFor } from "./hobStarters";
import { AppFrame } from "../frame/AppFrame";
import { DeskProvider, useDesk } from "../frame/DeskProvider";
import type { Page } from "../frame/page";
import { pulseStatus } from "../frame/pulseStatus";
import { Button } from "../ui/button";
import { date, labels, reportChatPath, type Artifact, type Delivery } from "./model";
import { Icon } from "./Icon";
import { ReportReading, readReportSections } from "./ReportReading";
import { HobPortrait, renderHearthPortrait } from "./HobPortrait";
import { ScheduleReceiptCard, useScheduleReceipts } from "./ScheduleReceiptCard";
import type { ConversationPresentation } from "../routes/BotRoom";
import { CatchUpButton, TodayPanel, TodaySheet, useTodayColumn } from "./TodayPanel";
import { TeachOnce } from "./TeachOnce";
import { botName, clock, deliveryKind, deliveryTag, deliveryUpdate, fileKilobytes, groupDeliveries, hobRole, isActiveJob, isSampleRequest, listTime, approveVersion, needsYouLabel, plainText, requestCopy } from "./presentation";
import { PendingRequestCard, RequestActions } from "./ApprovalDrawer";
import { HobManage, removeHob, setWorking } from "./HobManage";
import { serverNow } from "./progress";
import { personName } from "./WorkspaceIdentity";
import { threadLabel } from "./jobThreads";
import "./styles/system-settings.css";
import "./workshop.css";
import "./styles/today.css";
import "./styles/drawer.css";
import "./styles/new-job.css";
import "./styles/inbox.css";
import "./styles/team.css";
import "./styles/schedule.css";
import "./styles/command-bar.css";
import "./styles/progress.css";
import "./styles/thread.css";
import "./styles/board.css";
import "./styles/phone.css";

export function Badge({state}:{state:string}) {return <span className={`hb-badge ${state}`}>{labels[state]||state}</span>}
export const Portrait = HobPortrait;
function isToday(value:string) {return new Date(value).toDateString() === new Date().toDateString()}
function excerpt(text:string) {
  const plain=plainText(text).split(/\n\s*\n/)[0].replace(/^[ \t]*[-+] /gm,"").replace(/\s*\n\s*/g," · ");
  return plain.length>102?plain.slice(0,100).replace(/\s+\S*$/,"…"):plain;
}

export function Hearth({ pages }: { pages: readonly Page[] }) {
  return <DeskProvider><AppFrame pages={pages}/></DeskProvider>;
}

export function NotFound(){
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

export function LegacyAssignment(){
  const [params]=useSearchParams();const {bots}=useDesk();const bot=bots.find(b=>b.id===params.get("bot"));
  if(params.has("schedule"))return <Navigate to="/schedules/new" replace/>;
  return <Navigate to={bot?`/bots/${encodeURIComponent(bot.id)}`:"/"} replace/>;
}

export function Conversation(){
  const {botId}=useParams();const {state,bots,coordinator,team,user,inbox,taskRecords,work,debug,showDailyBrief,threads,newJob,topActions,reloadTeam}=useDesk();
  const ready=!!user;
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
  return <div className={`hb-conversation${column?" with-today":""}`}><BotRoom key={JSON.stringify([user,team?.id,bot.id])} conversationId={bot.id} onChanged={()=>void reloadTeam()} presentation={{main,onNewJob:text=>newJob({bot:main?"":bot.id,...(text&&{text})}),role:hobRole(bot),demo:state.demo,debug,example:main?state.chatExample:undefined,portrait:renderHearthPortrait,publications,report,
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

export function Inbox(){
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

export function HobProfile(){
  const {botId=""}=useParams();const {bots,state,mutate,reload,setRoster,setMessage,team}=useDesk();const b=bots.find(b=>b.id===botId);const navigate=useNavigate();const [text,setText]=useState(state.notes?.[botId]||"");
  // The write's own response updates the roster, so a list read that cannot complete leaves no stale switch or ghost hob.
  useEffect(()=>setText(state.notes?.[botId]||""),[botId,state.notes?.[botId]]);
  if(!b)return <p className="hb-empty">This hob is not in the selected workshop.</p>;
  return <div className="hb-page"><Link to="/hobs">← Your team</Link><div className="hb-byline hb-profile"><Portrait bot={b.id} size={75}/><div><h1>{b.display_name}</h1><p>{hobRole(b)}</p></div></div><div className="hb-actions"><Link className="hb-btn primary" to={`/bots/${encodeURIComponent(b.id)}`}>Chat with {b.display_name||b.id}</Link><Link className="hb-btn" to={`/schedules/monitor?bot=${b.id}`}>Add a monitor</Link></div><div className="hb-card stack"><h2>What {b.display_name} knows</h2><label htmlFor="hob-note">Standing notes</label><textarea id="hob-note" rows={4} maxLength={4000} value={text} onChange={e=>setText(e.target.value)}/><div><Button tone="primary" onClick={()=>void mutate("notes",{bot:b.id,team:team?.id||"",text}).then(()=>setMessage("Notes saved")).catch(e=>setMessage(e.message))}>Save notes</Button></div></div><HobManage bot={b} leadsTeam={team?.coordinator_bot_id===b.id?team.name:undefined} loadImpact={()=>api.botDeleteImpact(b.id)} onWorking={enabled=>setWorking(b,enabled,{updateBot:api.updateBot,reload,saved:bot=>setRoster(bots=>bots.map(x=>x.id===bot.id?bot:x)),setMessage})} onDelete={()=>removeHob(b,{deleteBot:api.deleteBot,reload,removed:()=>setRoster(bots=>bots.filter(x=>x.id!==b.id)),navigate,setMessage})}/><h2>Work history</h2><ul className="hb-joblist">{(state.jobs||[]).filter(j=>j.bot===b.id).map(j=><li key={j.id}><Link to={`/jobs/${j.id}`}>{j.title}</Link> <Badge state={j.state}/></li>)}</ul></div>;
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
