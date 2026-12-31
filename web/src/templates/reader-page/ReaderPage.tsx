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
  wide?: boolean;
  status?: string | false;
  /** Something new to look at, said once above the document. */
  news?: ReactNode;
  children?: ReactNode;
}

/** A row of tools and one document. */
export function ReaderPage({ back, start, end, bar, aside, wide, status, news, children, ...layout }: ReaderPageProps) {
  return <div className={`hb-readpage-page${wide ? " wide" : ""}${aside ? " with-aside" : ""}`}>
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
      {/* Beside the document when wide, above it when not. */}
      {aside && <div className="hb-readpage-aside">{aside}</div>}
      <div className="hb-readpage-column">
        <PageLayout {...layout}>
          {/* Always present, so a new message is announced. */}
          <div className="hb-readpage-status" role="status">{status && <EmptyNote>{status}</EmptyNote>}{news}</div>
          {children}
        </PageLayout>
      </div>
    </div>
  </div>;
}
