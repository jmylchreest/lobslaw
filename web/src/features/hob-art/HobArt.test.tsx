import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import type { Bot } from "../../api";
import { HobPortrait, PortraitFaces, PortraitSlots, workshopCapacity, workshopFaces, workshopPortraits } from "../hob-portrait";
import { HobArt } from "./HobArt";
import { painting } from "./paintings";

const hob = (id: string, day: number, lead = false) => ({ id, created_at: `2026-01-${String(day).padStart(2, "0")}`, is_coordinator: lead }) as Bot;
const full = [hob("bracken", 1, true), hob("hazel", 2), hob("quill", 3), ...Array.from({ length: 7 }, (_, i) => hob(`hob-${i}`, 4 + i))];
// Unpainted hobs are told apart by their slot.
const paintings = (bots: Bot[]) => { const slots = workshopPortraits(bots); return new Map(bots.map(bot => { const slot = slots.get(bot.id)!; return [bot.id, painting(slot).src ?? `face ${slot}`]; })); };

it("gives a full workshop ten different paintings", () => {
  expect(full).toHaveLength(workshopCapacity);
  expect(new Set(paintings(full).values()).size).toBe(10);
});

it("gives ten different paintings when none is a family name", () => {
  const strangers = Array.from({ length: 10 }, (_, i) => hob(`hob-${i}`, i + 1, i === 0));
  expect(new Set(paintings(strangers).values()).size).toBe(10);
});

it("keeps each painting when a later hob comes or goes", () => {
  const before = paintings(full.slice(0, 6)), after = paintings(full.slice(0, 7));
  for (const [id, src] of before) expect(after.get(id)).toBe(src);
  for (const [id, src] of paintings(full.slice(0, 5))) expect(before.get(id)).toBe(src);
});

it("keeps the family's paintings whoever else leaves", () => {
  const rest = paintings(full.filter(bot => !bot.id.startsWith("hob-0")));
  for (const id of ["bracken", "hazel", "quill"]) expect(rest.get(id)).toBe(paintings(full).get(id));
});

it("draws the painting for the hob's slot, as decoration", () => {
  const html = renderToStaticMarkup(<PortraitSlots value={new Map([["hazel", 1]])}><HobArt bot="hazel" /></PortraitSlots>);
  expect(html).toContain('data-tint="peach"');
  expect(html).toContain('src="/hob/scene-researcher.webp" alt=""');
});

it("draws the small face's own artwork large where no painting is of them", () => {
  const faces = workshopFaces(full);
  for (const bot of full.slice(3)) {
    const slots = workshopPortraits(full);
    const big = renderToStaticMarkup(<PortraitSlots value={slots}><PortraitFaces value={faces}><HobArt bot={bot.id} /></PortraitFaces></PortraitSlots>).replace(/^<div[^>]*>|<\/div>$/g, "");
    const small = renderToStaticMarkup(<PortraitFaces value={faces}><HobPortrait bot={bot.id} size={190} /></PortraitFaces>);
    expect(big).toBe(small);
  }
});
