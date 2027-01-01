import { createContext, use } from "react";
import type { Bot } from "../../api";
import { hobStarters } from "../../lib/hobStarters";

export const workshopCapacity = 10;
export const PortraitSlots = createContext<ReadonlyMap<string, number>>(new Map());
const names = ["bracken", "hazel", "quill"];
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

type Portrait = "bracken" | "custom" | (typeof hobStarters)[number]["portrait"];
export const PortraitFaces = createContext<ReadonlyMap<string, Portrait>>(new Map());
const sparePortraits: readonly Portrait[] = ["clover", "custom", ...hobStarters.map(starter => starter.portrait).filter(portrait => portrait !== "clover"), "bracken"];

const familyPortraits: readonly Portrait[] = ["bracken", "researcher", "writer"];

function rolePortrait(bot: Bot): Portrait {
  if (bot.is_coordinator) return "bracken";
  const sample = familyPortraits[family(bot.id)];
  if (sample) return sample;
  const starter = hobStarters.find(starter => starter.job === bot.description)
    ?? hobStarters.find(starter => starter.name === bot.display_name);
  return starter?.portrait ?? "custom";
}

/** Reserve each role's face before giving spare portraits to duplicates. */
export function workshopFaces(bots: Bot[], lead = bots.find(bot => bot.is_coordinator)?.id ?? bots.find(bot => family(bot.id) === 0)?.id) {
  const faces = new Map<string, Portrait>();
  const ordered = [...bots].sort((a,b) => (a.created_at ?? "").localeCompare(b.created_at ?? "") || a.id.localeCompare(b.id));
  const used = new Set<Portrait>();
  if (lead && bots.some(bot => bot.id === lead)) {
    faces.set(lead, "bracken");
    used.add("bracken");
  }
  for (const bot of ordered) {
    if (faces.has(bot.id)) continue;
    const portrait = rolePortrait(bot);
    if (!used.has(portrait)) {
      faces.set(bot.id, portrait);
      used.add(portrait);
    }
  }
  for (const bot of ordered) {
    if (!faces.has(bot.id)) {
      const portrait = sparePortraits.find(portrait => !used.has(portrait)) ?? rolePortrait(bot);
      faces.set(bot.id, portrait);
      used.add(portrait);
    }
  }
  return faces;
}

export function HobPortrait({ bot, state, size = 45, portrait }: {
  bot: string;
  state?: string;
  size?: number;
  portrait?: Portrait;
}) {
  const faces = use(PortraitFaces);
  const art = portrait ?? faces.get(bot) ?? (familyPortraits[family(bot)] ?? "custom");
  return <img className={`hb-portrait ${state || ""}`} src={`/hob/portrait-${art}.webp`} alt="" width={size} height={size} loading="lazy" decoding="async" />;
}

export const renderHearthPortrait = (id: string, size: number, state?: "working" | "waiting") => <HobPortrait bot={id} size={size} state={state}/>;
