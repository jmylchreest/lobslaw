import type { ReactNode } from "react";
import "./columns.css";

/** Two columns where there is room, one where there isn't. lead widens the first. */
export function Columns({ children, lead }: { children: ReactNode; lead?: boolean }) {
  return <div className={lead ? "hb-columns lead" : "hb-columns"}>{children}</div>;
}
