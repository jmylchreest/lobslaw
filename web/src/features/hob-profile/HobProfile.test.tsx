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
