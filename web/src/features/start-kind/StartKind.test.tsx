import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { StartKind } from "./StartKind";

it("marks where you are and links to the other", () => {
  const html = renderToStaticMarkup(<MemoryRouter initialEntries={["/jobs/new"]}><StartKind current="job" /></MemoryRouter>);
  expect(html).toMatch(/aria-current="page"[^>]*>A job<\/a>/);
  expect(html).toMatch(/href="\/schedules\/monitor"[^>]*>Watch for a change<\/a>/);
});
