import { useId, type ReactNode } from "react";
import "./card.css";

export function Card({ title, icon, foot, busy, children }: { title: string; icon?: ReactNode; foot?: ReactNode; busy?: boolean; children: ReactNode }) {
  const heading = useId();
  return <section className="hb-tile" aria-labelledby={heading} aria-busy={busy || undefined}>
    <div className="hb-tile-head"><h2 id={heading}>{title}</h2>{icon}</div>
    {children}
    {foot && <div className="hb-tile-foot">{foot}</div>}
  </section>;
}
