import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Section } from "./Section";

it("is a region named by its heading", () => {
  const html = renderToStaticMarkup(<Section title="Today">work</Section>);
  const id = html.match(/aria-labelledby="([^"]+)"/)![1];
  expect(html).toContain(`<h2 id="${id}">Today</h2>`);
});
