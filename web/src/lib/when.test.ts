import { expect, it } from "vitest";
import { dayIn, endedWhen, runWhen } from "./when";

const now = Date.parse("2026-12-09T12:00:00Z");
const at = (value: string) => Date.parse(value);

it("shows a 24-hour clock today, in the workspace's zone", () => {
  expect(endedWhen(at("2026-12-09T22:58:00Z"), now, "UTC")).toBe("22:58");
  expect(runWhen(at("2026-12-09T22:58:00Z"), now, "Asia/Tokyo")).toBe("Thu 07:58");
  expect(dayIn(at("2026-12-09T22:58:00Z"), "Asia/Tokyo")).toBe("2026-12-10");
});

it("dates what ended on another day, with the year if that differs", () => {
  expect(endedWhen(at("2026-12-08T22:58:00Z"), now, "UTC")).toBe("8 Dec");
  expect(endedWhen(at("2024-03-03T10:00:00Z"), now, "UTC")).toBe("3 Mar 2024");
});

it("names a weekday only within the next six days", () => {
  expect(runWhen(at("2026-12-15T06:30:00Z"), now, "UTC")).toBe("Tue 06:30");
  expect(runWhen(at("2026-12-16T06:30:00Z"), now, "UTC")).toBe("16 Dec 06:30");
  expect(runWhen(at("2026-12-07T06:30:00Z"), now, "UTC")).toBe("7 Dec 06:30");
});
