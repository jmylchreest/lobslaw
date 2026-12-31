import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { SystemSettings } from "./SystemSettings";

it("says it is loading, with a way back", () => {
  const html = renderToStaticMarkup(<MemoryRouter><SystemSettings /></MemoryRouter>);
  expect(html).toContain("Loading settings…");
  expect(html).toContain('href="/settings/delivery"');
});
