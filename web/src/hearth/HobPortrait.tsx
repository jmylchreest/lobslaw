import { createContext, use } from "react";
import type { Bot } from "../api";

export const workshopCapacity = 10;
export const PortraitSlots = createContext<ReadonlyMap<string, number>>(new Map());
const names = ["bracken", "fern", "pip"];
const family = (id: string) => names.indexOf(id.split("-").at(-1) ?? "");

export function workshopPortraits(bots: Bot[]) {
  const map = new Map<string, number>();
  const used = new Set<number>();
  const ordered = [...bots].sort((a,b) => (a.created_at ?? "").localeCompare(b.created_at ?? "") || a.id.localeCompare(b.id));
  const put = (bot: Bot, index: number) => { map.set(bot.id, index); used.add(index); };
  for (const bot of ordered) {
    const index = family(bot.id);
    if (index >= 0 && !used.has(index)) put(bot, index);
  }
  for (const bot of ordered) {
    if (!map.has(bot.id)) {
      const preferred = bot.is_coordinator ? [0, 3, 4, 5, 6, 7, 8, 9, 1, 2] : [3, 4, 5, 6, 7, 8, 9, 0, 1, 2];
      put(bot, preferred.find(slot => !used.has(slot)) ?? workshopCapacity + map.size);
    }
  }
  return map;
}

const characters = [
  ["#c1684e", "#f2c59a", "#463227", "braids"], ["#48797b", "#a8664b", "#2d241f", "glasses"],
  ["#a28643", "#df9e73", "#613c2c", "feather"], ["#62537e", "#e9b994", "#ece0be", "beard"],
  ["#607b46", "#b87958", "#392b25", "hood"], ["#af6342", "#f3ceb4", "#95452f", "earring"],
  ["#516482", "#c18562", "#352422", "stripe"],
];

export function portraitColors(slot: number) {
  return slot < 3 ? [
    ["#69814e", "#f4c19a", "#674932"], ["#b5593e", "#f6c291", "#693f26"], ["#67889a", "#fcd2a2", "#634431"],
  ][slot] : characters[(slot - 3) % characters.length];
}

export function HobPortrait({ bot, state, size = 45, slot }: {
  bot: string;
  state?: string;
  size?: number;
  slot?: number;
}) {
  const slots = use(PortraitSlots);
  const index = slot ?? slots.get(bot) ?? Math.max(0, family(bot));
  if (index < 3) {
    const art = index === 1
      ? (state === "waiting" ? "fern-waiting" : state === "working" ? "fern-working" : "fern-avatar")
      : index === 2
        ? (state === "working" ? "pip-working" : state === "delivered" ? "pip-asleep" : "pip-avatar")
        : state === "working" ? "hob-walking" : state === "waiting" ? "hob-listening" : "hob-face";
    return <img className={`hb-portrait ${state || ""}`} src={`/hob/${art}.webp`} alt="" width={size} height={size} />;
  }
  const [hat, skin, hair, prop] = portraitColors(index);
  const cap = prop === "hood" ? "M10 44Q11 8 34 3Q52 9 55 43L44 49Q42 23 32 23Q20 25 20 48Z" : prop === "stripe" ? "M8 25Q17 4 39 9L53 23L55 28Z" : "M9 29Q17 11 37 5Q48 6 53 28Z";
  return <svg className={`hb-portrait ${state||""}`} aria-hidden="true" width={size} height={size} viewBox="0 0 64 64">
    <circle cx="32" cy="32" r="32" fill="#eee1c5"/>
    <path d="M10 64Q12 50 28 47H37Q51 50 55 64" fill={hat}/>
    <path d="M13 35Q2 26 12 44L23 46M49 35Q60 26 52 43L41 46" fill={skin} stroke={hair} strokeWidth="1.4"/>
    <path d="M13 33Q11 17 32 15Q53 15 52 41L46 52H17Z" fill={hair}/>
    <path d="M16 32Q17 22 32 22Q46 22 48 32V39Q44 53 32 54Q20 53 16 39Z" fill={skin}/>
    {prop === "braids" && <path d="M16 33Q9 50 16 57M48 34Q52 50 46 57" stroke={hair} strokeWidth="5" fill="none"/>}
    {prop === "beard" && <path d="M17 41Q31 48 47 41Q41 58 32 59Q24 56 17 41" fill={hair}/>}
    <path d={cap} fill={hat} stroke={hair} strokeWidth="1.3"/>
    {prop !== "hood" && <path d="M10 28Q31 23 55 27L56 32Q31 29 9 34Z" fill={hat} stroke={hair} strokeWidth="1.3"/>}
    {prop === "feather" && <path d="M42 25Q54 4 60 8Q58 19 42 25Z" fill="#bf6247" stroke={hair} strokeWidth="1.2"/>}
    {prop === "stripe" && <path d="M14 23Q30 17 49 23" stroke="#dec89b" strokeWidth="3" fill="none"/>}
    <circle cx="25" cy="37" r="1.6" fill="#36271d"/><circle cx="39" cy="37" r="1.6" fill="#36271d"/>
    {prop === "glasses" && <path d="M21 34H29V41H21ZM35 34H43V41H35ZM29 36H35" stroke="#493824" strokeWidth="1.3" fill="none"/>}
    {prop === "earring" && <circle cx="51" cy="44" r="2.5" stroke="#ba863e" fill="none" strokeWidth="2"/>}
    <path d="M28 46Q32 49 36 46" stroke="#683d32" strokeLinecap="round" strokeWidth="1.2" fill="none"/>
  </svg>;
}
