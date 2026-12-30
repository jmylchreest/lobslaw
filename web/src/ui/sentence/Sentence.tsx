import { useId, type ReactNode } from "react";
import "./sentence.css";

/** A sentence with blanks to fill in. */
export function Sentence({ children }: { children: ReactNode }) {
  return <div className="hb-sentence">{children}</div>;
}

/** One blank: a control named for screen readers, sized to what it holds. */
export function Blank({ label, chars, children }: { label: string; chars: number; children: (props: { id: string; size: number }) => ReactNode }) {
  const id = useId();
  return <span className="hb-blank">
    <label className="sr-only" htmlFor={id}>{label}</label>
    {children({ id, size: chars })}
  </span>;
}
