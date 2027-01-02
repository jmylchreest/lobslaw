import type { ReactNode } from "react";
import { ButtonLink } from "../../ui/button-link";
import { EmptyNote } from "../../ui/empty-note";
import { PageLayout, type PageLayoutProps } from "../page-layout";
import "./reader-page.css";

export interface ReaderPageProps extends Omit<PageLayoutProps, "actions" | "children"> {
  /** Shown on phones, where the header is hidden. */
  back?: { to: string; label: string };
  start?: ReactNode;
  end?: ReactNode;
  /** The main actions, which sit at the bottom on phones. */
  bar?: ReactNode;
  aside?: ReactNode;
  /** Report actions follow the document when the columns wrap. */
  asideAfter?: boolean;
  wide?: boolean;
  status?: string | false;
  /** Something new to look at, said once above the document. */
  news?: ReactNode;
  children?: ReactNode;
}

/** A row of tools and one document. */
export function ReaderPage({ back, start, end, bar, aside, asideAfter, wide, status, news, children, ...layout }: ReaderPageProps) {
  return <div className={`hb-readpage-page${wide ? " wide" : ""}${aside ? " with-aside" : ""}${asideAfter ? " aside-after" : ""}`}>
    <div className="hb-readpage-tools">
      <div className="hb-readpage-start">
        {back && <span className="hb-readpage-back"><ButtonLink to={back.to} icon="back" iconOnly>{back.label}</ButtonLink></span>}
        {start}
      </div>
      <div className="hb-readpage-end">
        {end}
        {bar && <div className="hb-readpage-bar">{bar}</div>}
      </div>
    </div>
    <div className="hb-readpage-body">
      {/* Shared report panels keep their order when the columns wrap. */}
      {aside && !asideAfter && <aside className="hb-readpage-aside">{aside}</aside>}
      <div className="hb-readpage-column">
        <PageLayout {...layout}>
          {/* Always present, so a new message is announced. */}
          <div className="hb-readpage-status" role="status">{status && <EmptyNote>{status}</EmptyNote>}{news}</div>
          {children}
        </PageLayout>
      </div>
      {aside && asideAfter && <aside className="hb-readpage-aside">{aside}</aside>}
    </div>
  </div>;
}
