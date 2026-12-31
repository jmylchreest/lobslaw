import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { ScenePage } from "./ScenePage";

it("draws one heading, the house's ground and the cards below it", () => {
  const html = renderToStaticMarkup(<ScenePage title="All clear." intro="Nothing is running."><b>card</b></ScenePage>);
  expect(html.match(/<h1/g)).toHaveLength(1);
  expect(html.indexOf("hb-scene-ground")).toBeLessThan(html.indexOf("<b>card</b>"));
  expect(html).toContain('<div class="hb-scene-note" role="status"></div>');
});

it("says a note above the heading", () => {
  expect(renderToStaticMarkup(<ScenePage title="t" note="Some records did not load.">c</ScenePage>)).toContain("<p>Some records did not load.</p>");
});

it("steps a long title down, and leaves a short one alone", () => {
  expect(renderToStaticMarkup(<ScenePage title={"a".repeat(61)} close>c</ScenePage>)).toContain('class="hb-scene-page close long"');
  expect(renderToStaticMarkup(<ScenePage title={"a".repeat(60)}>c</ScenePage>)).toContain('class="hb-scene-page"');
});
