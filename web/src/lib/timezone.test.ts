import { afterEach, expect, it, vi } from "vitest";
import { browserTimeZone, FALLBACK_TIMEZONE, isTimeZone, timeZoneOrBrowser } from "./timezone";

const browserZone = (timeZone: unknown) => vi.spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions")
  .mockReturnValue({ timeZone } as Intl.ResolvedDateTimeFormatOptions);

afterEach(() => vi.restoreAllMocks());

it("uses the browser's zone when nothing is saved", () => {
  browserZone("Europe/London");
  expect(browserTimeZone()).toBe("Europe/London");
  expect(timeZoneOrBrowser("")).toBe("Europe/London");
  expect(timeZoneOrBrowser(undefined)).toBe("Europe/London");
});

it("keeps a saved zone", () => {
  browserZone("Europe/London");
  expect(timeZoneOrBrowser("America/New_York")).toBe("America/New_York");
  expect(timeZoneOrBrowser("UTC")).toBe("UTC");
});

it.each([undefined, "", "Not/AZone", "+01:00", "Local"])("falls back to UTC when the browser reports %j", zone => {
  browserZone(zone);
  expect(browserTimeZone()).toBe(FALLBACK_TIMEZONE);
});

it("falls back to UTC when Intl throws", () => {
  vi.spyOn(Intl, "DateTimeFormat").mockImplementation(() => { throw new RangeError("no Intl"); });
  expect(browserTimeZone()).toBe(FALLBACK_TIMEZONE);
  expect(isTimeZone("Europe/London")).toBe(false);
});

it("accepts IANA names and rejects offsets and unknown zones", () => {
  expect(isTimeZone("Europe/London")).toBe(true);
  expect(isTimeZone("America/Argentina/Buenos_Aires")).toBe(true);
  expect(isTimeZone("UTC")).toBe(true);
  for (const zone of [undefined, "", "+01:00", "Mars/Olympus", "europe london"]) expect(isTimeZone(zone)).toBe(false);
});
