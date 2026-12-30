import type { ReactNode } from "react";
import "./notice-bar.css";

/** A standing notice with the way to put it right. */
export function NoticeBar({ title, children, action }: { title: string; children: ReactNode; action: ReactNode }) {
  return <div className="hb-notice-bar">
    <p><strong>{title}</strong> {children}</p>
    {action}
  </div>;
}
