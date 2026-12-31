import { useId, type ReactNode } from "react";
import type { HobNowView } from "../../lib/hobNow";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { HobArt } from "../hob-art";
import { HobNow } from "../hob-now";
import "./hob-profile.css";

/** The cards about one hob: who and what now, then the rest. */
export function HobProfile({ about, tools, children }: { about: ReactNode; tools: ReactNode; children: ReactNode }) {
  return <div className="hb-hob-profile">
    {about}
    <div className="hb-hob-profile-tools">{tools}</div>
    <div className="hb-hob-profile-rest">{children}</div>
  </div>;
}

export function AboutHob({ now, busy, talk, onGive, onRest }: { now: HobNowView; busy: boolean; talk?: boolean; onGive: () => void; onRest: (rest: boolean) => void }) {
  const note = useId();
  const { bot, name } = now;
  return <section className="hb-hob-about" aria-label={`${name} now`}>
    <HobArt bot={bot.id} />
    <div className="hb-hob-about-body">
      <HobNow now={now} />
      <div className="hb-hob-about-actions">
        {talk && <ButtonLink tone="primary" to={`/bots/${encodeURIComponent(bot.id)}`}>{`Talk to ${name}`}</ButtonLink>}
        {bot.enabled && <Button tone={talk || now.status === "Needs you" ? "" : "primary"} onClick={onGive}>Give a job</Button>}
        <Button busy={busy} describedBy={note} onClick={() => onRest(bot.enabled)}>{bot.enabled ? "Rest for now" : "Wake up"}</Button>
      </div>
      <p id={note} className="hb-hob-about-note">{bot.enabled ? `While resting, ${name} takes no new work. Queued work waits.` : `${name} takes no new work. Queued work waits until ${name} is back.`}</p>
    </div>
  </section>;
}
