import type { ReactNode } from "react";
import { EmptyNote } from "../../ui/empty-note";
import { PageLayout, type PageLayoutProps } from "../page-layout";
import "./panel-page.css";

/** A page inside the one large panel, with any banner above it. */
export function PanelPage({ banner, empty, note, children, ...layout }: PageLayoutProps & { banner?: ReactNode; empty?: string | false; note?: string }) {
  return <div className={`hb-panel-page${banner ? " with-banner" : ""}`}>
    {banner}
    <div className="hb-panel-body">
      <PageLayout {...layout}>
        {children}
        {/* Always present, so a new message is announced. */}
        <div className="hb-panel-status" role="status">{empty && <EmptyNote>{empty}</EmptyNote>}</div>
      </PageLayout>
      {note && <p className="hb-panel-note">{note}</p>}
    </div>
  </div>;
}
