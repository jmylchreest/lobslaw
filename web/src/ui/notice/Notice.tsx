import type { ReactNode } from "react";
import "./notice.css";

/** Something went wrong, with a way to try again. */
export function Notice({ children, action }: { children: ReactNode; action?: ReactNode }) {
  return <div className="hb-notice-row" role="alert"><p>{children}</p>{action}</div>;
}
