import { useId, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { Icon } from "../../hearth/Icon";
import { date, fileHref, labels, type Job, type Version } from "../../hearth/model";
import { ReportReading } from "../../hearth/ReportReading";
import "./report-document.css";

export function ReportDocument({ text, demo }: { text: string; demo: boolean }) {
  return <div className="hb-report-doc"><ReportReading text={text} demo={demo} /></div>;
}

export function ReportCompare({ children }: { children: ReactNode }) {
  return <div className="hb-report-compare">{children}</div>;
}

/** One side of a comparison, with its own files. */
export function ReportVersion({ artifact, version, demo }: { artifact: string; version: Version; demo: boolean }) {
  const heading = useId();
  return <article className="hb-report-version" aria-labelledby={heading}>
    <h2 id={heading}>Version {version.number}</h2>
    <ReportDocument text={version.text} demo={demo} />
    {!!version.files?.length && <ul className="hb-report-files" aria-label="Attached files">
      {version.files.map(f => <li key={f.format}>
        <a href={fileHref(artifact, version.number, f.format)} download={f.name}><Icon name="files" size={16} />{f.name}</a>
      </li>)}
    </ul>}
  </article>;
}

export function WorkRecord({ job }: { job: Job }) {
  return <p className="hb-report-record">
    Job assigned {date(job.created)}. <Link to={`/jobs/${encodeURIComponent(job.id)}`}>View work record · {labels[job.state] || job.state}</Link>
  </p>;
}

/** With no delivery entry left, there is nothing to restore. */
export function ClearedEntry() {
  return <p className="hb-report-record">The list of deliveries was full and cleared this report’s entry, so it stays under Archived.</p>;
}
