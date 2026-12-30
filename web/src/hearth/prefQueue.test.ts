import { afterEach, expect, it, vi } from "vitest";
import type { Prefs } from "./model";
import { prefQueue, type PrefPatch } from "./prefQueue";

const start: Prefs = { sound: true, quietStart: "22:00", quietEnd: "07:00", timezone: "Europe/London", checksPaused: false };
afterEach(() => vi.restoreAllMocks());

function server() {
  const held = { prefs: start, writes: [] as Prefs[], unsaved: {} as PrefPatch, said: [] as string[], refuse: false };
  const waiting: (() => void)[] = [];
  const save = prefQueue({
    read: async () => held.prefs,
    write: next => new Promise<void>((done, fail) => waiting.push(() => {
      if (held.refuse) { held.refuse = false; fail(new Error("the node is busy")); return; }
      held.writes.push(held.prefs = next);
      done();
    })),
    unsaved: patch => { held.unsaved = patch; },
    answered: (group, status) => held.said.push(`${group} ${status.saved ?? status.error}`),
  });
  const answer = async () => {
    await vi.waitFor(() => expect(waiting).not.toHaveLength(0));
    waiting.shift()!();
    await new Promise(done => setTimeout(done));
  };
  return { held, save, answer, inFlight: () => waiting.length };
}

it("writes one at a time and never sends an in-between choice", async () => {
  const { held, save, answer, inFlight } = server();
  for (const timezone of ["Africa/Accra", "Africa/Cairo", "Asia/Tokyo", "Europe/Paris"]) save("timezone", { timezone });
  await answer();
  expect(inFlight()).toBeLessThanOrEqual(1);
  expect(held.unsaved).toEqual({ timezone: "Europe/Paris" });
  await answer();
  expect(held.writes.map(w => w.timezone)).toEqual(["Africa/Accra", "Europe/Paris"]);
  expect(held.said).toEqual(["timezone Saved."]);
  expect(held.unsaved).toEqual({});
});

it("changes only what the person changed, over whatever is there now", async () => {
  const { held, save, answer } = server();
  held.prefs = { ...start, timezone: "Asia/Kolkata", sound: false };
  save("quiet", { quietStart: "23:00", quietEnd: "07:00" });
  await answer();
  expect(held.writes).toEqual([{ ...start, timezone: "Asia/Kolkata", sound: false, quietStart: "23:00" }]);
});

it("keeps a newer choice showing when an older one is refused", async () => {
  const { held, save, answer } = server();
  held.refuse = true;
  save("quiet", { quietStart: "23:00", quietEnd: "07:00" });
  save("quiet", { quietStart: "23:30", quietEnd: "07:00" });
  await answer();
  expect(held.said).toEqual(["quiet Not saved. The node is busy"]);
  expect(held.unsaved).toEqual({ quietStart: "23:30", quietEnd: "07:00" });
  await answer();
  expect(held.prefs.quietStart).toBe("23:30");
  expect(held.said.at(-1)).toBe("quiet Saved.");
});

it("drops a refused choice, so the last accepted value shows again", async () => {
  const { held, save, answer } = server();
  held.refuse = true;
  save("sound", { sound: false });
  await answer();
  expect(held.unsaved).toEqual({});
  expect(held.prefs.sound).toBe(true);
});

it("never sends an empty time zone", async () => {
  vi.spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions").mockReturnValue({ timeZone: "America/Chicago" } as Intl.ResolvedDateTimeFormatOptions);
  const { held, save, answer } = server();
  held.prefs = { ...start, timezone: "" };
  save("sound", { sound: false });
  await answer();
  expect(held.writes[0]!.timezone).toBe("America/Chicago");
});
