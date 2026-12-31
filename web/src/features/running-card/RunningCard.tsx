import { Link } from "react-router-dom";
import { ALL_JOBS_PATH } from "../../hearth/jobThreads";
import { ProgressBar } from "../../hearth/HobProgress";
import type { UnderwayJob } from "../../lib/today";
import { Card } from "../../ui/card";
import "./running-card.css";

const SHOWN = 4;

/** What is running now, with the latest each hob reported. */
export function RunningCard({ jobs, empty = "Nothing running." }: { jobs: readonly UnderwayJob[]; empty?: string }) {
  return <Card title="Running" foot={<Link to={ALL_JOBS_PATH}>See all jobs</Link>}>
    {jobs.length ? <ul className="hb-running">
      {jobs.slice(0, SHOWN).map(job => {
        const said = job.percent !== undefined ? `${job.percent}%` : job.step;
        return <li key={job.id}>
          <Link to={job.to}><span>{job.title}</span>{said && <span className="hb-running-said">{said}</span>}</Link>
          {job.percent !== undefined && <ProgressBar percent={job.percent} label={`${job.title} progress`} />}
        </li>;
      })}
    </ul> : <p>{empty}</p>}
    {jobs.length > SHOWN && <p>And {jobs.length - SHOWN} more.</p>}
  </Card>;
}
