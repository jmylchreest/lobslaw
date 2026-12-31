import { useRef, type ReactNode } from "react";
import { useHousePlace } from "../../lib/housePlace";
import { PageLayout, type PageLayoutProps } from "../page-layout";
import "./scene-page.css";

/** Past this many characters a title takes a smaller step. */
const LONG_TITLE = 60;

/** A heading on the sky, cards along the bottom and the house standing on them. */
export function ScenePage({ note, more, close, high, low, children, ...layout }: PageLayoutProps & {
  note?: string; more?: ReactNode;
  /** Brings the cards up over the house, to stay on screen. */
  close?: boolean;
  /** Starts the cards under the heading, over the house. */
  high?: boolean;
  /** Less house on phones, so the card starts higher. */
  low?: boolean;
}) {
  const ground = useRef<HTMLDivElement>(null);
  const long = layout.title.length > LONG_TITLE;
  useHousePlace(ground, long);
  return <div className={["hb-scene-page", close && "close", low && "low", long && "long"].filter(Boolean).join(" ")}>
    {/* Always present, so a new note is announced. */}
    <div className="hb-scene-note" role="status">{note && <p>{note}</p>}</div>
    <PageLayout {...layout}>
      {!high && <div ref={ground} className="hb-scene-ground" aria-hidden="true" />}
      <div className="hb-scene-cards">{children}</div>
      {more && <p className="hb-scene-more">{more}</p>}
    </PageLayout>
  </div>;
}
