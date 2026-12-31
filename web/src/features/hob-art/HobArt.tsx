import { use } from "react";
import { HobPortrait, PortraitSlots } from "../../hearth/HobPortrait";
import { painting } from "./paintings";
import "./hob-art.css";

/** A hob's own painting, or their face drawn large. */
export function HobArt({ bot }: { bot: string }) {
  const slot = use(PortraitSlots).get(bot) ?? 0, { src, tint } = painting(slot);
  return <div className="hb-hob-art" data-tint={tint}>{src ? <img src={src} alt="" loading="lazy" decoding="async" /> : <HobPortrait bot={bot} slot={slot} size={190} />}</div>;
}
