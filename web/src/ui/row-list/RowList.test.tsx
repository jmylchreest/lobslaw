import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Row, RowList } from "./RowList";

it("opens a row with details from a button", () => {
  const html = renderToStaticMarkup(<RowList><Row title="Morning brief" detail="Daily">More</Row></RowList>);
  expect(html).toMatch(/<ul class="hb-rows"><li class="hb-row">.*<button type="button" class="hb-row-main" aria-expanded="false"/);
  expect(html).toContain("hidden");
});

it("has no button when there is nothing to open", () => {
  expect(renderToStaticMarkup(<RowList><Row title="Morning brief" end="Use" /></RowList>)).not.toContain("<button");
});
