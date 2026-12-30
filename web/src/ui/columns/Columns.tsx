import type { ReactNode } from "react";
import "./columns.css";

/** Two columns where there is room, one where there isn't. */
export function Columns({ children }: { children: ReactNode }) {
  return <div className="hb-columns">{children}</div>;
}
