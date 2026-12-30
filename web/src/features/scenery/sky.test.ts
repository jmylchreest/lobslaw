import { expect, it } from "vitest";
import { sceneAt, skyAt, sunHeight, sunTimes } from "./sky";

const channel = (value: number) => value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
const rgb = (hex: string) => [1, 3, 5].map(at => parseInt(hex.slice(at, at + 2), 16) / 255);
const luminance = (colour: number[]) => 0.2126 * channel(colour[0]) + 0.7152 * channel(colour[1]) + 0.0722 * channel(colour[2]);
const contrast = (a: number, b: number) => (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);

const zone = "Europe/London";
const days = [[2, 20], [5, 21], [8, 22], [11, 21]];
const clock = (minutes: number) => `${Math.floor(minutes / 60)}:${String(minutes % 60).padStart(2, "0")}`;

it("keeps text on the sky readable all day, all year", () => {
  const failures: string[] = [];
  for (const [month, day] of days) for (let minutes = 0; minutes < 24 * 60; minutes += 5) {
    const now = new Date(2026, month, day, 0, minutes);
    const { top, middle, ink } = skyAt(sunHeight(minutes, sunTimes(now, zone)));
    // Headings sit where the sky runs from top to middle.
    for (const down of [0.08, 0.21, 0.34]) {
      const from = rgb(top), to = rgb(middle), sky = from.map((value, i) => value + (to[i] - value) * down / 0.38);
      const ratio = contrast(luminance(sky), luminance(rgb(ink)));
      if (ratio < 4.5) failures.push(`${day}/${month + 1} ${clock(minutes)} at ${down}: ${ratio.toFixed(2)}`);
    }
  }
  expect(failures).toEqual([]);
});

it("has longer days in summer, the other way round in the south", () => {
  const length = (month: number, place: string) => { const { rise, set } = sunTimes(new Date(2026, month, 21, 12), place); return set - rise; };
  expect(length(5, zone)).toBeGreaterThan(15 * 60);
  expect(length(11, zone)).toBeLessThan(9 * 60);
  expect(length(5, "Australia/Sydney")).toBeLessThan(length(11, "Australia/Sydney"));
});

it("uses six to six where it does not know the place", () => {
  expect(sunTimes(new Date(2026, 5, 21), "UTC")).toEqual({ rise: 360, set: 1080 });
});

it("shows stars and the moon at night, birds by day", () => {
  const night = sceneAt(new Date(2026, 11, 30, 23), zone), day = sceneAt(new Date(2026, 11, 30, 12), zone);
  expect([night["--stars"], night["--moon"], night["--birds"]]).toEqual(["1.00", "1", "0.00"]);
  expect([day["--stars"], day["--moon"], day["--birds"]]).toEqual(["0.00", "0", "1.00"]);
});
