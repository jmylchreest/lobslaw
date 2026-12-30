import { use } from "react";
import { PortraitSlots } from "../../hearth/HobPortrait";
import { painting } from "./paintings";
import "./hob-art.css";

/** A hob's own painting on its colour. */
export function HobArt({ bot }: { bot: string }) {
  const { src, tint } = painting(use(PortraitSlots).get(bot) ?? 0);
  return <div className="hb-hob-art" data-tint={tint}><img src={src} alt="" loading="lazy" decoding="async" /></div>;
}
