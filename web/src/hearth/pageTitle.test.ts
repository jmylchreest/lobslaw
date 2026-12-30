import { expect, it } from "vitest";
import { matchPage } from "../frame/page";
import { pages } from "../pages";
import { pageTitle } from "./pageTitle";

const title = (pathname: string, needsYou = 0, name?: string) => pageTitle(matchPage(pages, { pathname })?.page.title, needsYou, name);

it("names the page, as the router matches it", () => {
  expect(["/", "/board", "/Board/", "/inbox", "/inbox/d1", "/jobs/new", "/schedules/monitor", "/artifacts/a1", "/hobs", "/threads", "/settings/delivery", "/no-such-page"].map(path => title(path)))
    .toEqual(["Hob", "Board · Hob", "Board · Hob", "Inbox · Hob", "Inbox · Hob", "New job · Hob", "Watch for a change · Hob", "Files · Hob", "Team · Hob", "Jobs · Hob", "Settings · Hob", "Hob"]);
});

it("names no page for a path the router does not know", () => {
  for (const path of ["/settings/delivery/extra", "/inbox/d1/extra", "/schedules/other", "/shared", "/learned/extra"]) expect(title(path), path).toBe("Hob");
});

it("leads with how many requests need you and prefers a hob's or job's own name", () => {
  expect(title("/", 2)).toBe("(2) Hob");
  expect(title("/inbox", 1)).toBe("(1) Inbox · Hob");
  expect(title("/bots/fern", 0, "Fern")).toBe("Fern · Hob");
  expect(title("/threads/scan", 3, "Pricing\u202Escan")).toBe("(3) Pricing scan · Hob");
});
