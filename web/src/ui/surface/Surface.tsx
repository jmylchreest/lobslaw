import type { ReactNode } from "react";
import "./surface.css";

/** A plain card, with an optional ruled foot. */
export function Surface({ children, foot }: { children: ReactNode; foot?: ReactNode }) {
  return <div className="hb-surface">
    {children}
    {foot && <div className="hb-surface-foot">{foot}</div>}
  </div>;
}
