import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { hobStarters } from "../../lib/hobStarters";
import { expect, it } from "vitest";
import type { Bot } from "../../api";
import { HobPortrait, PortraitFaces, workshopFaces, workshopPortraits } from "./HobPortrait";

it("preserves ten different painting slots even with repeated family names", () => {
  const bots = ["bracken", "hazel", "quill", "second-hazel", "third-hazel", "rowan", "clover", "ash", "moss", "hazel-2"].map(id => ({ id } as Bot));
  const slots = workshopPortraits(bots);
  expect(new Set(slots.values()).size).toBe(10);
  expect([slots.get("bracken"), slots.get("hazel"), slots.get("quill")]).toEqual([0, 1, 2]);
  expect(workshopPortraits(bots.reverse())).toEqual(slots);
});

it("gives the sample team their role faces before matching starters, including the fallback lead", () => {
  const bots = ["bracken", "hazel", "quill"].map(id => ({ id, display_name: "Custom name", description: "Custom role" } as Bot));
  expect(workshopFaces(bots)).toEqual(new Map([["bracken", "bracken"], ["hazel", "researcher"], ["quill", "writer"]]));
  for (const [id, portrait] of [["hazel", "researcher"], ["quill", "writer"]]) {
    expect(renderToStaticMarkup(createElement(HobPortrait, { bot: id }))).toContain(`src="/hob/portrait-${portrait}.webp"`);
  }
  expect(workshopFaces([{ id: "lead", is_coordinator: true } as Bot]).get("lead")).toBe("bracken");
  expect(workshopFaces([{ id: "lead" } as Bot], "lead").get("lead")).toBe("bracken");
  expect(workshopFaces([{ id: "crew-bracken" } as Bot]).get("crew-bracken")).toBe("bracken");
});

it("recognises every starter by its saved job even after renaming", () => {
  for (const starter of hobStarters) {
    const bot = { id: "renamed", display_name: "My hob", description: starter.job } as Bot;
    expect(workshopFaces([bot]).get(bot.id)).toBe(starter.portrait);
  }
});

it("uses a starter name when its description was edited, preferring the job when they disagree", () => {
  for (const starter of hobStarters) {
    const bot = { id: "renamed", display_name: starter.name, description: "An edited role" } as Bot;
    expect(workshopFaces([bot]).get(bot.id)).toBe(starter.portrait);
  }
  expect(workshopFaces([{ id: "mixed", display_name: "Researcher", description: hobStarters[1].job } as Bot]).get("mixed")).toBe("clover");
});

it("gives unknown hobs custom, then unused faces in creation order", () => {
  const bots = ["z", "a", "b"].map((id, i) => ({ id, created_at: `2026-01-0${i + 1}` } as Bot));
  expect([...workshopFaces(bots).values()]).toEqual(["custom", "clover", "researcher"]);
  expect(workshopFaces([...bots].reverse())).toEqual(workshopFaces(bots));
});

it("reserves starter faces before allocating spares to duplicates", () => {
  const bots = [
    { id: "first", created_at: "2026-01-01" },
    { id: "second", created_at: "2026-01-02" },
    { id: "brief", created_at: "2026-01-03", description: hobStarters[1].job },
    { id: "research", created_at: "2026-01-04", description: hobStarters[0].job },
    { id: "another-research", created_at: "2026-01-05", description: hobStarters[0].job },
  ] as Bot[];
  const faces = workshopFaces(bots);
  expect(faces.get("first")).toBe("custom");
  expect(faces.get("brief")).toBe("clover");
  expect(faces.get("research")).toBe("researcher");
  expect(faces.get("second")).toBe("writer");
  expect(faces.get("another-research")).toBe("watchkeeper");
  expect(new Set(faces.values()).size).toBe(bots.length);
});

it("uses all eight faces before reusing portraits", () => {
  const bots = Array.from({ length: 10 }, (_, i) => ({ id: `hob-${i}`, created_at: String(i).padStart(2, "0"), is_coordinator: i === 0 } as Bot));
  const faces = workshopFaces(bots);
  expect(new Set(bots.slice(0, 8).map(bot => faces.get(bot.id))).size).toBe(8);
  expect(faces.size).toBe(10);
});

it("renders the allocated face with state, fixed dimensions and deferred image loading", () => {
  for (const state of ["working", "waiting", "delivered"]) {
    const html = renderToStaticMarkup(createElement(PortraitFaces, { value: new Map([["worker", "engineer" as const]]) }, createElement(HobPortrait, { bot: "worker", state, size: 32 })));
    expect(html).toContain('src="/hob/portrait-engineer.webp"');
    expect(html).toContain(`class="hb-portrait ${state}"`);
    for (const attribute of ['alt=""', 'width="32"', 'height="32"', 'loading="lazy"', 'decoding="async"']) expect(html).toContain(attribute);
    expect(html).not.toContain("<svg");
  }
  expect(renderToStaticMarkup(createElement(HobPortrait, { bot: "unknown" }))).toContain('src="/hob/portrait-custom.webp"');
});
