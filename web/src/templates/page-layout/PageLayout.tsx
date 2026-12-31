import type { ReactNode } from "react";
import "./page-layout.css";

export interface PageLayoutProps { title: string; eyebrow?: string; intro?: string; actions?: ReactNode; children: ReactNode }

/** The one heading, its actions and the main column. */
export function PageLayout({ title, eyebrow, intro, actions, children }: PageLayoutProps) {
  return <div className="hb-page-layout">
    <header className="hb-page-head">
      <div>
        {eyebrow && <p className="hb-page-eyebrow">{eyebrow}</p>}
        <h1 className="hb-page-title" tabIndex={-1}>{title}</h1>
        {intro && <p className="hb-page-intro">{intro}</p>}
      </div>
      {actions}
    </header>
    <div className="hb-page-main">{children}</div>
  </div>;
}
