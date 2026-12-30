import type { ReactNode } from "react";
import { Icon } from "../../hearth/Icon";
import "./disclosure.css";

/** A section that opens below. It opens itself if a field inside is refused. */
export function Disclosure({ summary, children }: { summary: string; children: ReactNode }) {
  return <details className="hb-disclosure" onInvalidCapture={event => { event.currentTarget.open = true; }}>
    <summary>{summary}<Icon name="chevron" size={14} /></summary>
    <div className="hb-disclosure-body">{children}</div>
  </details>;
}
