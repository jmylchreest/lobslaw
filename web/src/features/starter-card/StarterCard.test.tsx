import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { StarterCard } from "./StarterCard";

it("adds the named hob from the catalogue", () => {
  const html = renderToStaticMarkup(<MemoryRouter><StarterCard name="Daily Brief" description="Summarises." slot={1} /></MemoryRouter>);
  expect(html).toContain('href="/bots/new?starter=Daily+Brief"');
  expect(html).toContain('aria-label="Add this hob: Daily Brief"');
});
