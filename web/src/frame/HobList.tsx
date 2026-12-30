import { useId } from "react";
import { Link, NavLink } from "react-router-dom";
import { useChatSessions } from "../components/ChatSessions";
import { HobPortrait as Portrait } from "../hearth/HobPortrait";
import { Icon } from "../hearth/Icon";
import { JobThreadRows } from "../hearth/JobThread";
import { channelThreads } from "../hearth/jobThreads";
import { hobRequests } from "../hearth/phone";
import { hobStatus } from "../hearth/presentation";
import { progressForHob, progressView, serverNow } from "../hearth/progress";
import { useFrameDesk } from "./DeskProvider";
import { pulseStatus } from "./pulseStatus";

const closedWork = new Set(["done", "failed", "cancelled"]);

/** Hobs and job threads beside a chat. */
export function HobList({ current: chatBot, home, thread, onSchedules }: { current?: string; home: boolean; thread?: string; onSchedules: boolean }) {
  const { state, error, bots, coordinator, approvals: teamApprovals, work, inbox: summary, threads } = useFrameDesk();
  const { sessions } = useChatSessions();
  const pulse = pulseStatus(state);
  const navIds = useId();
  return <aside className="hb-channels">
    <nav className="hb-channel-list" aria-label="Conversations">
      <div className="hb-channel-group" role="group" aria-labelledby={`${navIds}-hobs`}>
        <div className="hb-eyebrow" id={`${navIds}-hobs`}>Hobs</div>
        {[...(coordinator ? [coordinator] : []), ...bots.filter(b => b.id !== coordinator?.id)].map(b => {
          const isCoordinator = b.id === coordinator?.id;
          const active = chatBot === b.id || isCoordinator && home;
          const status = hobStatus(b, state, teamApprovals, sessions, work);
          const requests = hobRequests(summary, sessions, b.id);
          const tone = status === "Working" ? "working" : status === "Needs you" ? "attention" : "";
          // How many hobs are doing work the lead handed out.
          const helping = isCoordinator && status === "Working"
            ? new Set(work.filter(i => i.sender === `bot:${b.id}` && i.recipient !== b.id && !closedWork.has(i.status)).map(i => i.recipient)).size : 0;
          const line = helping ? `coordinating ${helping} ${helping === 1 ? "hob" : "hobs"}` : status.toLowerCase();
          const trailing = requests > 0 ? `, ${requests} ${requests === 1 ? "request" : "requests"}` : isCoordinator ? ", lead" : "";
          // The latest progress goes under the name.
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
      {threads.length > 0 && <JobThreadRows threads={channelThreads(threads, serverNow(state))} current={thread} labelId={`${navIds}-threads`} />}
    </nav>
    {(pulse.warning || !!error || state?.prefs.checksPaused && !onSchedules) && <div className="hb-pulse">
      <b><Icon name="pulse" size={16} /> {error ? "Hearth status unavailable" : pulse.label}</b>
      <p>{pulse.time}</p>
      {state?.prefs.checksPaused && !onSchedules && <p>Automatic source checks paused. <Link to="/schedules">Resume on Schedules →</Link></p>}
      <Link to="/settings/delivery">Settings →</Link>
    </div>}
  </aside>;
}
