import type { ReactNode } from "react";
import "./callout.css";

/** A dark card: a fact, a line about it and one action. */
export function Callout({ title, children, action }: { title: string; children: ReactNode; action: ReactNode }) {
  return <div className="hb-callout">
    <p><strong>{title}</strong><span>{children}</span></p>
    {action}
  </div>;
}
