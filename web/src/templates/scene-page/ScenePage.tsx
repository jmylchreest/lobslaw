import { useRef, type ReactNode } from "react";
import { useHousePlace } from "../../lib/housePlace";
import { PageLayout, type PageLayoutProps } from "../page-layout";
import "./scene-page.css";

/** A heading on the sky, cards along the bottom and the house standing on them. */
export function ScenePage({ note, more, low, children, ...layout }: PageLayoutProps & { note?: string; more?: ReactNode; /** Less house on phones, so the card starts higher. */ low?: boolean }) {
  const ground = useRef<HTMLDivElement>(null);
  useHousePlace(ground);
  return <div className={`hb-scene-page${low ? " low" : ""}`}>
    {/* Always present, so a new note is announced. */}
    <div className="hb-scene-note" role="status">{note && <p>{note}</p>}</div>
    <PageLayout {...layout}>
      <div ref={ground} className="hb-scene-ground" aria-hidden="true" />
      <div className="hb-scene-cards">{children}</div>
      {more && <p className="hb-scene-more">{more}</p>}
    </PageLayout>
  </div>;
}
