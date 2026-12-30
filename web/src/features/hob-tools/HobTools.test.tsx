import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import type { Bot } from "../../api";
import { HobTools } from "./HobTools";

const catalogue = ["a", "b", "c", "d", "e", "f", "web_search"].map(name => ({ name, description: `Does ${name}` }));
const card = (tools: string[], extra: { catalogue?: typeof catalogue; error?: string } = { catalogue }) => renderToStaticMarkup(
  <HobTools bot={{ id: "fern", tools } as Bot} name="Fern" onRetry={() => {}} onSave={() => {}} onRefuse={() => {}} {...extra} />);

it("shows a few switches, the common ones first, and offers the rest", () => {
  const html = card([]);
  expect(html.match(/role="switch"/g)).toHaveLength(6);
  expect(html.indexOf("Search the web")).toBeLessThan(html.indexOf("Does a"));
  expect(html).toContain("Show all 7 tools");
  expect(html).toContain("The usual tools.");
});

it("shows only the listed tools on", () => {
  const html = card(["web_search"]);
  expect(html.match(/aria-checked="true"/g)).toHaveLength(1);
});

it("says while listing, and why it could not", () => {
  expect(card([], {})).toContain("Listing tools…");
  expect(card([], { error: "Offline." })).toContain("Tools could not be listed. ");
  expect(card([], { error: "Offline." })).toContain(">Try again</button>");
});
