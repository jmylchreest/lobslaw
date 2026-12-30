import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { WeekColumns, WeekList } from "./WeekAhead";

const entry = { key: "a", time: "09:00", title: "Morning brief", often: "Every day", bot: "fern", paused: true };
const days = [{ date: "2026-12-30", entries: [entry] }, { date: "2026-12-31", entries: [] }];

it("puts today first and marks a paused run", () => {
  const html = renderToStaticMarkup(<WeekColumns days={days} />);
  expect(html).toMatch(/Wednesday 30 December.*Today.*09:00.*Morning brief.*Paused.*Thursday 31 December/);
});

it("lists the first day on a phone", () => {
  expect(renderToStaticMarkup(<WeekList days={days} />)).toContain("Every day · Paused");
});

it("calls a day empty only when every run is known", () => {
  const empty = [{ date: "2026-12-30", entries: [] }];
  expect(renderToStaticMarkup(<WeekList days={empty} />)).toContain("Nothing on this day.");
  const html = renderToStaticMarkup(<WeekList days={empty} partial />);
  expect(html).toContain("No known runs on this day.");
  expect(html).not.toContain("Nothing on this day.");
});
