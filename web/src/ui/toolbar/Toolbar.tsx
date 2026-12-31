import { useId, type ReactNode } from "react";
import "./toolbar.css";

/** A row of controls that wraps, with an optional word before them. */
export function Toolbar({ label, children }: { label?: string; children: ReactNode }) {
  const id = useId();
  return <div className="hb-filter-row" role={label ? "group" : undefined} aria-labelledby={label && id}>
    {label && <span id={id}>{label}</span>}
    {children}
  </div>;
}
