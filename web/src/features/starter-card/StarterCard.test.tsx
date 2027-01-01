import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { hobStarters } from "../../lib/hobStarters";
import { StarterCard } from "./StarterCard";

it("adds the named hob from the catalogue", () => {
  const html = renderToStaticMarkup(<MemoryRouter><StarterCard name="Daily Brief" description="Summarises." slot={1} /></MemoryRouter>);
  expect(html).toContain('href="/bots/new?starter=Daily+Brief"');
  expect(html).toContain('aria-label="Add this hob: Daily Brief"');
});

it("shows each starter's role face regardless of its card slot", () => {
  for (const starter of hobStarters) {
    const html = renderToStaticMarkup(<MemoryRouter><StarterCard name={starter.name} description={starter.description} slot={0} /></MemoryRouter>);
    expect(html).toContain(`src="/hob/portrait-${starter.portrait}.webp"`);
  }
});
