import { expect, it, vi } from "vitest";
import { Overtaken, savePreferences } from "./savePreferences";

const prefs = { sound: true, quietStart: "22:00", quietEnd: "07:00", timezone: "Europe/London", checksPaused: false };
const read = (change = {}) => async () => ({ ...prefs, ...change });

it("keeps what someone else changed elsewhere", async () => {
  const write = vi.fn(async () => {});
  await savePreferences({ sound: false }, { sound: true }, read({ timezone: "Asia/Tokyo" }), write);
  expect(write).toHaveBeenCalledExactlyOnceWith({ ...prefs, timezone: "Asia/Tokyo", sound: false });
});

it("writes nothing over someone else's change to the same preference", async () => {
  const write = vi.fn(async () => {});
  await expect(savePreferences({ timezone: "UTC" }, { timezone: "Europe/London" }, read({ timezone: "Asia/Tokyo" }), write)).rejects.toBeInstanceOf(Overtaken);
  expect(write).not.toHaveBeenCalled();
});

it("goes ahead when they chose the same thing", async () => {
  const write = vi.fn(async () => {});
  await savePreferences({ sound: false }, { sound: true }, read({ sound: false }), write);
  expect(write).toHaveBeenCalledOnce();
});

it("never sends an empty time zone", async () => {
  vi.spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions").mockReturnValue({ timeZone: "America/Chicago" } as Intl.ResolvedDateTimeFormatOptions);
  const write = vi.fn(async () => {});
  await savePreferences({ sound: false }, { sound: true }, read({ timezone: "" }), write);
  expect(write).toHaveBeenCalledWith({ ...prefs, sound: false, timezone: "America/Chicago" });
  vi.restoreAllMocks();
});
