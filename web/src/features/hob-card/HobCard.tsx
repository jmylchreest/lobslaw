import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import { hobRole } from "../../hearth/presentation";
import type { HobNowView } from "../../lib/hobNow";
import { toolsSummary } from "../../lib/hobTools";
import { ButtonLink } from "../../ui/button-link";
import { KeepFocus } from "../../ui/keep-focus";
import { HobArt } from "../hob-art";
import { HobNow } from "../hob-now";
import "./hob-card.css";

/** Hobs in columns; focus stays put when one leaves. */
export function HobCards({ children }: { children: ReactNode }) {
  return <KeepFocus><ul className="hb-hob-cards">{children}</ul></KeepFocus>;
}

export function HobCard({ now }: { now: HobNowView }) {
  const { bot, name, status } = now, id = encodeURIComponent(bot.id);
  return <li>
    <article className="hb-hob-card" data-status={status} aria-labelledby={`hob-${bot.id}`}>
      <HobArt bot={bot.id} />
      <div className="hb-hob-card-body">
        <div>
          <h2 id={`hob-${bot.id}`}><Link to={`/hobs/${id}`}>{name}</Link></h2>
          <p className="hb-hob-card-role">{hobRole(bot)}</p>
        </div>
        <HobNow now={now} />
        <p className="hb-hob-card-tools">{toolsSummary(bot)}</p>
        <div className="hb-hob-card-actions">
          <ButtonLink tone="primary" to={`/bots/${id}`} label={`Talk to ${name}`}>Talk</ButtonLink>
          <ButtonLink to={`/hobs/${id}`} label={`Tools and notes for ${name}`}>Tools and notes</ButtonLink>
        </div>
      </div>
    </article>
  </li>;
}
