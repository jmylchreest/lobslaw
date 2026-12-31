import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Card } from "./Card";

it("names the card by its heading", () => {
  const html = renderToStaticMarkup(<Card title="Running">x</Card>);
  const id = html.match(/aria-labelledby="([^"]+)"/)![1];
  expect(html).toContain(`<h2 id="${id}">Running</h2>`);
  expect(html).not.toContain("hb-tile-foot");
});
