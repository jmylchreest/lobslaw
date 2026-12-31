import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import type { Bot } from "../../api";
import { HobTools } from "./HobTools";

const catalogue = [..."abcdefghijkl"].map(name => ({ name, description: `Does ${name}` })).concat({ name: "web_search", description: "Find things" });
const card = (tools: string[], extra: { error?: string; unread?: boolean } = {}) => renderToStaticMarkup(<MemoryRouter>
  <HobTools bot={extra.unread ? undefined : { id: "fern", tools } as Bot} catalogue={catalogue} name="Fern" onRetry={() => {}} error={extra.error} change="/bots/fern?settings" />
</MemoryRouter>);

it("lists what the hob may use, with no switches, and links to the editor", () => {
  const html = card([]);
  expect(html).not.toContain('role="switch"');
  expect(html).toContain("except GitHub writes, which must be named, and tools kept for the lead.");
  expect(html.indexOf("Search the web")).toBeLessThan(html.indexOf("Does a"));
  expect(html).toContain("Show all 13 tools");
  expect(html).toMatch(/aria-label="Change what Fern may do"[^>]*href="\/bots\/fern\?settings"/);
});

it("names what is not available just now without calling it uninstalled", () => {
  const html = card(["web_search", "tidy-up"]);
  expect(html).toContain("Also named, but not available just now or a learned guide: tidy-up.");
  expect(html).not.toContain("installed");
  expect(html).not.toContain("Does a");
});

it("lists nothing until it has been read, or when it could not be", () => {
  expect(card([], { unread: true })).toContain("Reading what Fern may do…");
  expect(card([], { unread: true })).not.toContain("Search the web");
  const failed = card([], { error: "Offline." });
  expect(failed).toContain("Could not read what Fern may do. ");
  expect(failed).not.toContain("Search the web");
  expect(failed).toContain(">Try again</button>");
});
