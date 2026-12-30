import { Link } from "react-router-dom";
import { labels, type Job } from "../../hearth/model";
import { Card } from "../../ui/card";
import "./work-history.css";

/** Every job a hob has had, with where it got to. */
export function WorkHistory({ jobs }: { jobs: readonly Job[] }) {
  return <div className="hb-work-history">
    <Card title="Work history">
      {jobs.length ? <ul>
        {jobs.map(job => <li key={job.id}><Link to={`/jobs/${encodeURIComponent(job.id)}`}>{job.title}</Link><span>{labels[job.state] || job.state}</span></li>)}
      </ul> : <p>No jobs yet.</p>}
    </Card>
  </div>;
}
