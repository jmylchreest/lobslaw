import { expect, it } from "vitest";
import { blankWatch, keptWatch, openingWatch, testSentence, watchRequest, type WatchMemory } from "./watchFields";

it("sends the exact consented fix, and none unless asked for", () => {
  const fields = { ...blankWatch, name: "Source watch", url: "https://example.test/status", key: "test-only-token", fixUrl: "https://example.test/reset", fixBody: '{"reset":true}', consent: true };
  const { fix, ...typed } = fields;
  const sent = { ...typed, interval: 15 };
  expect(fix).toBe(false);
  expect(watchRequest({ ...fields, fix: true }, "team")).toEqual({ ...sent, team: "team" });
  expect(watchRequest(fields, "team")).toEqual({ ...sent, team: "team", fixUrl: "", fixBody: "" });
});

it("says whether a read would make the hob act", () => {
  expect(testSentence("healthy", "", "Fern")).toBe("Tried just now. It says “healthy”, so Fern would stay quiet for now.");
  expect(testSentence("down", "down", "Fern")).toContain("Fern would act at the first check.");
});

it("sends what the server will keep, without stray spaces", () => {
  expect(watchRequest({ ...blankWatch, name: " a ", url: "u ", field: " f", investigation: " i " })).toMatchObject({ name: "a", url: "u", field: "f", investigation: "i" });
});

it("keeps a draft without its key, identifier or consent", () => {
  expect(keptWatch({ ...blankWatch, name: "Status", key: "test-only-token", identifier: "test-only-name", consent: true, fix: true })).toEqual({ ...blankWatch, name: "Status", fix: true });
});

it("opens on the kept draft until that very draft is known to be saved", () => {
  const draft = { ...blankWatch, name: "Status", bot: "fern" };
  const memory: WatchMemory = { draft, sent: draft, secret: true, save: "r1" };
  expect(openingWatch(memory, [{ request: "r2" }, {}], null)).toEqual({ saved: false, draft, secret: true });
  expect(openingWatch(memory, null, null).draft).toBe(draft);
  expect(openingWatch(memory, [], "fern").draft).toBe(draft);
  expect(openingWatch(memory, [], "bracken").draft).toEqual({ ...draft, bot: "bracken" });
  expect(openingWatch(memory, [{ request: "r1" }], null)).toEqual({ saved: true, draft: blankWatch, secret: false });
  const changed = { ...draft, name: "Other" };
  expect(openingWatch({ ...memory, draft: changed }, [{ request: "r1" }], null)).toEqual({ saved: false, draft: changed, secret: true });
});
