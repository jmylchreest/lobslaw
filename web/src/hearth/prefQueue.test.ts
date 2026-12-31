import { afterEach, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import type { Prefs } from "./model";
import { prefQueue, type PrefPatch } from "./prefQueue";

const start: Prefs = { sound: true, quietStart: "22:00", quietEnd: "07:00", timezone: "Europe/London", checksPaused: false };
afterEach(() => vi.useRealTimers());

/** One workspace, as the server keeps it, and any number of open tabs. */
function workspace() {
  const node = { prefs: start, sent: [] as PrefPatch[], refuse: 0, lose: false, down: false };
  const waiting: (() => void)[] = [];
  function tab() {
    const seen = { unsaved: {} as PrefPatch, said: [] as string[], shown: start };
    const queue = prefQueue({
      read: async () => { if (node.down) throw new TypeError("Failed to fetch"); return node.prefs; },
      write: patch => new Promise<void>((done, fail) => waiting.push(() => {
        if (node.refuse) { fail(new ApiError(node.refuse, "the node is busy")); node.refuse = 0; return; }
        node.sent.push(patch);
        node.prefs = { ...node.prefs, ...patch };
        if (node.lose) fail(new TypeError("Failed to fetch"));
        else done();
      })),
      accept: patch => { seen.shown = { ...seen.shown, ...patch }; },
      unsaved: patch => { seen.unsaved = patch; },
      say: (group, status) => seen.said.push(`${group} ${status.saving ? "Saving" : status.saved ?? status.error}`),
    });
    return { seen, ...queue };
  }
  const answer = async (which = 0) => {
    await vi.waitFor(() => expect(waiting.length).toBeGreaterThan(which));
    waiting.splice(which, 1)[0]();
    await new Promise(done => setTimeout(done));
  };
  return { node, tab, answer, inFlight: () => waiting.length };
}

it("writes one at a time and never sends an in-between choice", async () => {
  const { node, tab, answer, inFlight } = workspace(), { seen, save } = tab();
  for (const timezone of ["Africa/Accra", "Africa/Cairo", "Asia/Tokyo", "Europe/Paris"]) save("timezone", { timezone });
  await answer();
  expect(inFlight()).toBeLessThanOrEqual(1);
  expect(seen.unsaved).toEqual({ timezone: "Europe/Paris" });
  await answer();
  expect(node.sent).toEqual([{ timezone: "Africa/Accra" }, { timezone: "Europe/Paris" }]);
  expect(seen.said).toEqual(["timezone Saved."]);
  expect(seen.unsaved).toEqual({});
});

it("sends only what was changed, so two tabs at once both keep theirs", async () => {
  const { node, tab, answer } = workspace(), one = tab(), two = tab();
  one.save("sound", { sound: false });
  two.save("timezone", { timezone: "Asia/Tokyo" });
  // The second tab's save lands while the first is still on its way.
  await answer(1);
  await answer(0);
  expect(node.prefs).toEqual({ ...start, sound: false, timezone: "Asia/Tokyo" });
  expect([one.seen.said, two.seen.said]).toEqual([["sound Saved."], ["timezone Saved."]]);
});

it("keeps a newer choice showing when an older one is refused", async () => {
  const { node, tab, answer } = workspace(), { seen, save } = tab();
  node.refuse = 500;
  save("quiet", { quietStart: "23:00" });
  save("quiet", { quietStart: "23:30" });
  await answer();
  expect(seen.said).toEqual(["quiet Not saved. The node is busy"]);
  expect(seen.unsaved).toEqual({ quietStart: "23:30" });
  await answer();
  expect(node.prefs.quietStart).toBe("23:30");
  expect(seen.said.at(-1)).toBe("quiet Saved.");
});

it("drops a refused choice, so the last accepted value shows again", async () => {
  const { node, tab, answer } = workspace(), { seen, save } = tab();
  node.refuse = 500;
  save("sound", { sound: false });
  await answer();
  expect(seen).toMatchObject({ unsaved: {}, shown: start });
});

it("looks before saying a lost answer was not saved", async () => {
  const { node, tab, answer } = workspace(), { seen, save, settled } = tab();
  node.lose = true;
  save("sound", { sound: false });
  await answer();
  await settled();
  expect(seen.said).toEqual(["sound Saved."]);
  expect(seen.shown.sound).toBe(false);
});

it("moves on to the next choice when one gets no answer at all", async () => {
  const { node, tab, answer } = workspace(), { seen, save, settled } = tab();
  node.lose = node.down = true;
  save("sound", { sound: false });
  save("quiet", { quietStart: "", quietEnd: "" });
  await answer();
  expect(seen.said).toEqual(["sound This may not be saved. Could not reach this node. Try again in a moment."]);
  node.lose = false;
  await answer();
  await settled();
  expect(seen.said.at(-1)).toBe("quiet Saved.");
});

it("says it is saving once a choice has waited a second, even behind another", async () => {
  vi.useFakeTimers();
  const { seen, save } = workspace().tab();
  save("sound", { sound: false });
  save("quiet", { quietStart: "", quietEnd: "" });
  await vi.advanceTimersByTimeAsync(900);
  expect(seen.said).toEqual([]);
  await vi.advanceTimersByTimeAsync(200);
  expect(seen.said).toEqual(["sound Saving", "quiet Saving"]);
});

it("asks for a reload when the node has no such address", async () => {
  const { node, tab, answer } = workspace(), { seen, save } = tab();
  node.refuse = 404;
  save("sound", { sound: false });
  await answer();
  expect(seen.said).toEqual(["sound Not saved. This page and this node are on different versions. Reload the page and try again."]);
  expect([seen.shown, node.prefs]).toEqual([start, start]);
});
