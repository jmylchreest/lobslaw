import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import type { HobNowView } from "../../lib/hobNow";
import { HobCard, HobCards } from "./HobCard";

const bot = { id: "fern", display_name: "Fern", description: "Research", tools: ["web_search"] };
const html = renderToStaticMarkup(<MemoryRouter><HobCards><HobCard now={{ bot, name: "Fern", status: "Available" } as unknown as HobNowView} /></HobCards></MemoryRouter>);

it("names the card by its hob and says what they do and can use", () => {
  expect(html).toContain('<article class="hb-hob-card" data-status="Available" aria-labelledby="hob-fern">');
  expect(html).toMatch(/<h2 id="hob-fern"><a href="\/hobs\/fern"[^>]*>Fern<\/a><\/h2>/);
  expect(html).toContain(">Research</p>");
  expect(html).toContain("Can use: Search the web.");
});

it("leads to their chat and their page, each named for the hob", () => {
  expect(html).toMatch(/aria-label="Talk to Fern"[^>]*href="\/bots\/fern"/);
  expect(html).toMatch(/aria-label="Tools and notes for Fern"[^>]*href="\/hobs\/fern"/);
});
