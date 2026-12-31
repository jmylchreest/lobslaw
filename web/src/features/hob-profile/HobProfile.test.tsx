import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import type { HobNowView } from "../../lib/hobNow";
import { AboutHob } from "./HobProfile";


const about = (enabled: boolean, talk?: boolean) => renderToStaticMarkup(<MemoryRouter>
  <AboutHob now={{ bot: { id: "fern", enabled }, name: "Fern", status: enabled ? "Available" : "Off duty" } as HobNowView} busy={false} talk={talk} onGive={() => {}} onRest={() => {}} />
</MemoryRouter>);

it("offers a job and a rest to a hob at work", () => {
  expect(about(true)).toContain(">Give a job</button>");
  expect(about(true)).toContain(">Rest for now</button>");
  expect(about(true)).not.toContain("Talk to");
});

it("offers only to wake a resting one", () => {
  expect(about(false)).not.toContain("Give a job");
  expect(about(false)).toContain(">Wake up</button>");
});

it("adds Talk where there is no chat beside the page", () => {
  expect(about(true, true)).toContain(">Talk to Fern</span></a>");
});

const now = (extra: Partial<HobNowView>) => renderToStaticMarkup(<MemoryRouter>
  <AboutHob now={{ bot: { id: "fern", enabled: false }, name: "Fern", status: "Off duty", ...extra } as HobNowView} busy={false} onGive={() => {}} onRest={() => {}} />
</MemoryRouter>);

it("shows a chat question with a way to answer it", () => {
  const html = now({ question: "Read the notebook?" });
  expect(html).toContain("Fern has a question");
  expect(html).toContain("Read the notebook?");
  expect(html).toMatch(/href="\/bots\/fern"[^>]*>Answer<\/a>/);
});

it("says a resting hob is finishing a job, with its link", () => {
  const html = now({ active: { id: "j1", title: "Price scan", state: "working" } as HobNowView["active"] });
  expect(html).toContain("Resting");
  expect(html).toMatch(/Still finishing <a[^>]*href="\/jobs\/j1"[^>]*>Price scan/);
});

it.each(["queued", "admitted"])("does not call a %s job unfinished work", state => {
  const html = now({ active: { id: "j1", title: "Price scan", state } as HobNowView["active"] });
  expect(html).toMatch(/Waiting until they’re back: <a[^>]*>Price scan/);
  expect(html).not.toContain("Still finishing");
});
