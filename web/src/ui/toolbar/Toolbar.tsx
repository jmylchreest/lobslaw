import type { ReactNode } from "react";
import "./toolbar.css";

/** A row of controls that wraps. */
export function Toolbar({ children }: { children: ReactNode }) {
  return <div className="hb-filter-row">{children}</div>;
}
