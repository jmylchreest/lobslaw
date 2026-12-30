import { EmptyNote } from "../../ui/empty-note";
import { PageLayout, type PageLayoutProps } from "../page-layout";
import "./panel-page.css";

/** A page inside the one large panel. */
export function PanelPage({ empty, note, children, ...layout }: PageLayoutProps & { empty?: string | false; note?: string }) {
  return <div className="hb-panel-page">
    <PageLayout {...layout}>
      {children}
      {/* Always present, so a new message is announced. */}
      <div className="hb-panel-status" role="status">{empty && <EmptyNote>{empty}</EmptyNote>}</div>
    </PageLayout>
    {note && <p className="hb-panel-note">{note}</p>}
  </div>;
}
