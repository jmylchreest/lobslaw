import type { ReactNode } from "react";
import "./notice.css";

/** A problem with a way out. A standing one is not announced. */
export function Notice({ title, children, action, standing }: { title?: string; children: ReactNode; action?: ReactNode; standing?: boolean }) {
  return <div className="hb-notice-row" role={standing ? undefined : "alert"}><p>{title && <><strong>{title}</strong>{" "}</>}{children}</p>{action}</div>;
}
