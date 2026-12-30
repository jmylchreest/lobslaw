import type { ReactNode } from "react";
import "./columns.css";

/** Sections side by side where there is room for two. */
export function Columns({ children }: { children: ReactNode }) {
  return <div className="hb-columns">{children}</div>;
}
