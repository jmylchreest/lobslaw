import type { ReactNode } from "react";
import "./stack.css";

/** Things one under another, evenly spaced. */
export function Stack({ children }: { children: ReactNode }) {
  return <div className="hb-stack-even">{children}</div>;
}
