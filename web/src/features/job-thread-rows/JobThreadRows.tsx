import { Link } from "react-router-dom";
import { ALL_JOBS_PATH, threadLabel, threadPath, type JobThread } from "../../hearth/jobThreads";
import "./job-thread-rows.css";

/** One job in a list of threads: its number coloured by state, its title, and the state and request count in words. */
function ThreadRow({ thread }: { thread: JobThread }) {
  const requests = thread.needs ? `, ${thread.needs} ${thread.needs === 1 ? "request" : "requests"}` : "";
  const label = threadLabel(thread);
  return <Link to={threadPath(thread.id)} className={`hb-thread-row ${thread.tone}`}>
    {label && <span className="hb-thread-number">{label}</span>}
    <span className="hb-thread-title"><bdi dir="auto">{thread.title}</bdi></span>
    <span className="sr-only">, {thread.state}{requests}</span>
    {thread.needs > 0 && <span className="hb-count" aria-hidden="true">{thread.needs}</span>}
  </Link>;
}

/** The channel list's Job threads group: the rows it was given, then All jobs. */
export function JobThreadRows({ threads, labelId }: { threads: readonly JobThread[]; labelId: string }) {
  return <div className="hb-thread-group" role="group" aria-labelledby={labelId}>
    <div className="hb-eyebrow" id={labelId}>Job threads</div>
    {threads.map(thread => <ThreadRow key={thread.id} thread={thread} />)}
    <Link className="hb-channel-link" to={ALL_JOBS_PATH}>All jobs</Link>
  </div>;
}
