import { useId, type ReactNode } from "react";
import "./inline.css";

/** Things side by side, with an optional word before them. */
export function Inline({ label, children }: { label?: string; children: ReactNode }) {
  const id = useId();
  return <div className="hb-inline" role={label ? "group" : undefined} aria-labelledby={label && id}>
    {label && <span id={id}>{label}</span>}
    {children}
  </div>;
}
