import { useRef } from "react";
import { Link } from "react-router-dom";
import { api, type Bot } from "../api";
import { useChatReports, useChatSessions } from "../components/ChatSessions";
import { Markdown } from "../components/Markdown";
import { useLoad } from "../components/ui";
import { toComposer } from "../features/chat-panel";
import { useDesk } from "../frame/DeskProvider";
import { BotRoom, type ConversationPresentation } from "../routes/BotRoom";
import { PendingRequestCard } from "./ApprovalDrawer";
import { startersFor } from "./hobStarters";
import { HobPortrait, renderHearthPortrait } from "./HobPortrait";
import { Icon } from "./Icon";
import { threadLabel } from "./jobThreads";
import { fileHref, type Artifact } from "./model";
import { botName, clock, fileKilobytes, hobRole } from "./presentation";
import { serverNow } from "./progress";
import { ReportReading } from "./ReportReading";
import { ScheduleReceiptCard, useScheduleReceipts } from "./ScheduleReceiptCard";
import { personName } from "./WorkspaceIdentity";

type Props = {
  bot: Bot;
  /** Also called when its report is removed. */
  onDetach?: () => void;
  /** Beside a page, where the panel draws the heading. */
  panel?: boolean;
  headerActions?: ConversationPresentation["headerActions"]; actionsSlot?: HTMLElement | null;
};

/** One hob's chat with everything the Hearth adds to it. */
export function HobChat({ bot, onDetach, panel, headerActions, actionsSlot }: Props) {
  const {state,bots,coordinator,team,user,inbox,taskRecords,debug,threads,newJob,reloadTeam}=useDesk();
  const {sessions}=useChatSessions();
  const {reports,attach}=useChatReports();
  const asked=reports[bot.id];
  const {receipts,stale,reload}=useScheduleReceipts(bot.id,user,!!sessions[bot.id]?.busy);
  const main=bot.id===coordinator?.id;
  // A real lead offers first tasks it can carry out; the sample has its own example.
  const serverTools=useLoad(()=>main&&!state.demo?api.tools():Promise.resolve([]),[main,state.demo]).data;
  const chip=useRef<HTMLDivElement>(null);
  const attached=state.artifacts?.find(a=>a.id===asked?.id&&a.bot===bot.id&&(!team||a.team===team.id));
  const attachedVersion=attached?.versions.find(v=>v.number===asked?.version);
  const report=attached&&attachedVersion?{
    reference:{id:attached.id,version:attachedVersion.number},
    label:<div ref={chip} className="hb-chat-report"><Icon name="files" size={17}/><div><small>Asking about</small><Link to={`/artifacts/${encodeURIComponent(attached.id)}?version=${attachedVersion.number}`}>{attached.title}</Link><span> · v{attachedVersion.number}</span></div><button type="button" className="hb-icon-btn" onClick={()=>{toComposer(chip.current);attach(bot.id);onDetach?.()}} aria-label="Remove report context" title="Remove report context">×</button></div>,
  }:undefined;
  const publications:ConversationPresentation["publications"]=(state.deliveries||[]).filter(d=>(!team||d.team===team.id)&&(d.bot===bot.id||main&&!!d.turn)).filter(d=>!!d.turn||!!d.artifact&&!d.archived).map(d=>{
    const artifact=state.artifacts?.find(a=>a.id===d.artifact),version=artifact?.versions.find(v=>v.number===d.version);
    const text=d.text||version?.text;
    return {id:d.id,at:Date.parse(d.date),node:<div className="msg hb-posted-message"><HobPortrait bot={d.bot} size={32}/><div className="grow"><div className="from">{botName(bots,d.bot)}<time dateTime={d.date}>{clock(Date.parse(d.date))}</time></div>{d.kind!=="reminder"&&<strong>{d.title}</strong>}{text&&(version?<ReportReading text={text} demo={state.demo}/>:<Markdown>{text}</Markdown>)}{artifact&&version&&<AttachedFiles artifact={artifact} version={version.number}/>}</div></div>};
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
  // The hob that is waiting shows what it waits on, in its own conversation.
  const name=bot.display_name||bot.id;
  const pending=[
    ...inbox.waiting.filter(j=>j.bot===bot.id).map(j=>{const thread=threads.find(t=>t.id===j.id),label=thread&&threadLabel(thread);return <PendingRequestCard key={`job:${j.id}`} bot={bot.id} name={name} job={j} approval={taskRecords.find(t=>t.id===j.task)} demo={state.demo} at={Date.parse(j.created)} context={label?`asks permission in ${label}`:undefined}/>}),
    ...inbox.otherApprovals.filter(a=>a.actor===`bot:${bot.id}`).map(a=><PendingRequestCard key={`task:${a.id}`} bot={bot.id} name={name} approval={a} at={Date.parse(a.createdAt||"")||Date.now()}/>),
  ];
  const place=JSON.stringify([user,team?.id,bot.id]);
  return <BotRoom key={place} conversationId={bot.id} onChanged={()=>void reloadTeam()} presentation={{main,panel,place,onNewJob:text=>newJob({bot:main?"":bot.id,...(text&&{text})}),role:hobRole(bot),demo:state.demo,debug,example:main?state.chatExample:undefined,portrait:renderHearthPortrait,publications,report,
    taskRecords,liveJobs:{bots:bots.map(b=>b.id),reports:liveReports,progress:state.progress,now:serverNow(state)},pending:pending.length?pending:undefined,
    suggestions:main&&state.chatExample?[{label:"Try an example",text:state.chatExample}]
      :main&&!state.demo&&serverTools?startersFor(bot.tools,serverTools.map(t=>t.name)).slice(0,3).map(s=>({label:s.start,text:s.first,firstOnly:true})):undefined,you:personName(user),
    actionsSlot,headerActions,
  }}/>;
}

function AttachedFiles({artifact,version}:{artifact:Artifact;version:number}){
  const files=artifact.versions.find(v=>v.number===version)?.files||[];
  if(!files.length)return null;
  return <section className="hb-files"><h3>Attached files</h3>{files.map(f=><a key={f.format} href={fileHref(artifact.id,version,f.format)} download={f.name}><span className="hb-file-tag">{f.format.toUpperCase()}</span><span><b>{f.name}</b><small>{fileKilobytes(f.size)} KB</small></span><strong>Download <Icon name="download" size={15}/></strong></a>)}</section>;
}
