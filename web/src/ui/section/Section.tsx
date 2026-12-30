import { useId, type ReactNode } from "react";
import "./section.css";

export function Section({ title, children }: { title: string; children: ReactNode }) {
  const heading = useId();
  return <section className="hb-section" aria-labelledby={heading}>
    <h2 id={heading}>{title}</h2>
    {children}
  </section>;
}
