import { useId, useState, type ReactNode } from "react";
import { Icon } from "../../hearth/Icon";
import "./row-list.css";

export function RowList({ children }: { children: ReactNode }) {
  return <ul className="hb-rows">{children}</ul>;
}

/** A lead picture, a title and detail, and an end slot. Children open under the title. */
export function Row({ lead, title, detail, end, children }: { lead?: ReactNode; title: string; detail?: ReactNode; end?: ReactNode; children?: ReactNode }) {
  const [open, setOpen] = useState(false);
  const more = useId();
  const words = <span className="hb-row-words"><strong>{title}</strong>{detail && <span className="hb-row-detail">{detail}</span>}</span>;
  return <li className="hb-row">
    <div className="hb-row-line">
      {lead}
      {children
        ? <button type="button" className="hb-row-main" aria-expanded={open} aria-controls={more} onClick={() => setOpen(!open)}>{words}<Icon name="chevron" size={14} /></button>
        : <div className="hb-row-main">{words}</div>}
      {end}
    </div>
    {children && <div className="hb-row-more" id={more} hidden={!open}>{children}</div>}
  </li>;
}

/** Lines and actions inside an opened row. */
export function RowActions({ children }: { children: ReactNode }) {
  return <div className="hb-row-actions">{children}</div>;
}
