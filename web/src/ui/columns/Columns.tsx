import type { ReactNode } from "react";
import "./columns.css";

/** `lead` widens the first column. */
export function Columns({ children, lead }: { children: ReactNode; lead?: boolean }) {
  return <div className={lead ? "hb-columns lead" : "hb-columns"}>{children}</div>;
}
