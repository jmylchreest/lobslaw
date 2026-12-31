import { expect, it } from "vitest";
import { blankWatch, testSentence, watchRequest } from "./watchFields";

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
