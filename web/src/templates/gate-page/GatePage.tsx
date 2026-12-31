import { useId, type ReactNode } from "react";
import "./gate-page.css";

/** One card and the house, with no menu. */
export function GatePage({ title, children }: { title: string; children: ReactNode }) {
  const heading = useId();
  return <main id="hearth-main" className="hb-gate" tabIndex={-1}>
    <section className="hb-gate-card" aria-labelledby={heading}>
      <span className="hb-wordmark" role="img" aria-label="Hob"><img src="/hob/wordmark-hob.webp" width={150} alt="" /></span>
      <h1 id={heading} tabIndex={-1}>{title}</h1>
      {children}
    </section>
  </main>;
}
