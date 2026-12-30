import { useId, type ReactNode, type Ref } from "react";
import "./section.css";

/** With a ref, the section can take focus. */
export function Section({ title, children, ref }: { title: string; children: ReactNode; ref?: Ref<HTMLElement> }) {
  const heading = useId();
  return <section ref={ref} tabIndex={ref ? -1 : undefined} className="hb-section" aria-labelledby={heading}>
    <h2 id={heading}>{title}</h2>
    {children}
  </section>;
}
