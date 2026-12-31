import { Icon, type IconName } from "../../hearth/Icon";
import type { Mark, RecordRow } from "../../lib/jobView";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Card } from "../../ui/card";
import { KeepFocus } from "../../ui/keep-focus";
import { Row, RowList } from "../../ui/row-list";
import "./job-record.css";

const icons: Record<Mark, IconName> = { done: "check", running: "working", waiting: "lock", failed: "alert", next: "clock", file: "files" };

/** What has happened on a job, one row each. */
export function JobRecord({ title, rows, empty, onAnswer }: { title: string; rows: readonly RecordRow[]; empty: string; onAnswer?: () => void }) {
  return <div className="hb-job-record-card">
    <Card title={title}>
      {rows.length ? <KeepFocus><RowList>{rows.map(row => <Row key={row.key}
        lead={<span className="hb-job-mark" data-mark={row.mark} aria-hidden="true"><Icon name={icons[row.mark]} size={16} /></span>}
        title={row.title}
        detail={row.detail && <span className="hb-job-said">{row.detail}</span>}
        end={row.answer ? <Button label="Review request" onClick={onAnswer}>Review</Button> : row.link ? <ButtonLink to={row.link.to} label={row.link.name}>{row.link.label}</ButtonLink> : row.end && <span className="hb-job-status" data-mark={row.mark}>{row.end}</span>} />)}
      </RowList></KeepFocus> : <p>{empty}</p>}
    </Card>
  </div>;
}
