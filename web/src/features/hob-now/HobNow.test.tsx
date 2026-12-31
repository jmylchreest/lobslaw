import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import type { HobNowView } from "../../lib/hobNow";
import { HobNow } from "./HobNow";

const fern = { id: "fern", display_name: "Fern" };
const now = (fields: Partial<HobNowView> = {}) => renderToStaticMarkup(<MemoryRouter>
  <HobNow now={{ bot: fern, name: "Fern", status: "Available", ...fields } as HobNowView} />
</MemoryRouter>);

it("says a free hob is ready, and a resting one is resting", () => {
  expect(now()).toContain(">Ready for a job</p>");
  expect(now()).toContain("Nothing delivered yet.");
  expect(now({ status: "Off duty" })).toContain(">Resting</p>");
  expect(now({ status: "Off duty" })).not.toContain("Nothing delivered");
});

it("links the last delivery and the next run", () => {
  const html = now({ delivery: { id: "brief", title: "Workshop brief", date: "2026-12-06T12:30:00Z" } as HobNowView["delivery"],
    next: { title: "Daily check", next: "2099-01-05T06:30:00Z" } as HobNowView["next"] });
  expect(html).toMatch(/href="\/inbox\/brief"[^>]*>Workshop brief/);
  expect(html).toContain("Daily check");
  expect(html).toContain('dateTime="2099-01-05T06:30:00Z"');
});

it("names a conversation when a busy hob has no job", () => {
  const html = now({ status: "Working" });
  expect(html).toContain(">In a conversation</p>");
  expect(html).toMatch(/href="\/bots\/fern"[^>]*>Watch Fern work</);
  expect(html).not.toContain('role="progressbar"');
});

it("still says a resting hob is resting beside what waits", () => {
  const html = now({ status: "Off duty", review: { id: "scan", title: "Pricing scan", state: "uncertain" } as HobNowView["review"] });
  expect(html).toContain(">Resting</p>");
  expect(html).toContain("Review what happened");
});
