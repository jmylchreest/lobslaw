import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import type { Bot } from "../../api";
import { PortraitSlots, workshopCapacity, workshopPortraits } from "../../hearth/HobPortrait";
import { HobArt } from "./HobArt";
import { painting } from "./paintings";

const hob = (id: string, day: number, lead = false) => ({ id, created_at: `2026-01-${String(day).padStart(2, "0")}`, is_coordinator: lead }) as Bot;
const full = [hob("bracken", 1, true), hob("fern", 2), hob("pip", 3), ...Array.from({ length: 7 }, (_, i) => hob(`hob-${i}`, 4 + i))];
const paintings = (bots: Bot[]) => { const slots = workshopPortraits(bots); return new Map(bots.map(bot => [bot.id, painting(slots.get(bot.id)!).src])); };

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
  for (const id of ["bracken", "fern", "pip"]) expect(rest.get(id)).toBe(paintings(full).get(id));
});

it("draws the painting for the hob's slot, as decoration", () => {
  const html = renderToStaticMarkup(<PortraitSlots value={new Map([["fern", 1]])}><HobArt bot="fern" /></PortraitSlots>);
  expect(html).toContain('data-tint="peach"');
  expect(html).toContain('src="/hob/fern-working.webp" alt=""');
});
