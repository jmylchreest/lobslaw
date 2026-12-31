import { useEffect, useRef, type ReactNode } from "react";
import { Icon } from "../../hearth/Icon";
import "./disclosure.css";

/** A section that opens below, by itself when something inside is refused. */
export function Disclosure({ summary, reveal, children }: { summary: string; reveal?: string; children: ReactNode }) {
  const section = useRef<HTMLDetailsElement>(null);
  useEffect(() => {
    if (reveal) section.current!.open = true;
  }, [reveal]);
  return <details ref={section} className="hb-disclosure" onInvalidCapture={event => { event.currentTarget.open = true; }}>
    <summary>{summary}<Icon name="chevron" size={14} /></summary>
    <div className="hb-disclosure-body">{children}</div>
  </details>;
}
