import { useRef, type ReactNode } from "react";
import { useHousePlace } from "../../lib/housePlace";
import { PageLayout, type PageLayoutProps } from "../page-layout";
import "./scene-page.css";

/** A heading on the sky, cards along the bottom and the house standing on them. */
export function ScenePage({ note, more, close, high, children, ...layout }: PageLayoutProps & {
  note?: string; more?: ReactNode;
  /** Brings the cards up over the house, to stay on screen. */
  close?: boolean;
  /** Starts the cards under the heading, over the house. */
  high?: boolean;
}) {
  const ground = useRef<HTMLDivElement>(null);
  useHousePlace(ground);
  return <div className={close ? "hb-scene-page close" : "hb-scene-page"}>
    {/* Always present, so a new note is announced. */}
    <div className="hb-scene-note" role="status">{note && <p>{note}</p>}</div>
    <PageLayout {...layout}>
      {!high && <div ref={ground} className="hb-scene-ground" aria-hidden="true" />}
      <div className="hb-scene-cards">{children}</div>
      {more && <p className="hb-scene-more">{more}</p>}
    </PageLayout>
  </div>;
}
