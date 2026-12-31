import { expect, it } from "vitest";
import { arrivedSince, reportVisit } from "./reportVisit";

it("keeps the version it opened with when a newer one arrives", () => {
  const first = reportVisit(undefined, null, [1]);
  const then = reportVisit(first, null, [1, 2]);
  expect(then).toBe(first);
  expect([then.shown, arrivedSince(first, [1]), arrivedSince(then, [1, 2])]).toEqual([1, undefined, 2]);
});

it("shows what the address asks for, and what it opened with when the address asks for nothing", () => {
  const first = reportVisit(undefined, null, [1]), second = reportVisit(first, "2", [1, 2]);
  expect(second.shown).toBe(2);
  const back = reportVisit(second, null, [1, 2]);
  expect(back.shown).toBe(1);
  // Seen once, it is no longer news.
  expect(arrivedSince(back, [1, 2])).toBeUndefined();
  expect(arrivedSince(back, [1, 2, 3])).toBe(3);
});

it("says nothing of versions already there when an old one was opened", () => {
  const old = reportVisit(undefined, "1", [1, 2]);
  expect([old.shown, arrivedSince(old, [1, 2]), arrivedSince(old, [1, 2, 3])]).toEqual([1, undefined, 3]);
  expect(reportVisit(old, null, [1, 2]).shown).toBe(2);
});

it("doesn't jump when a version the address named turns up late", () => {
  const early = reportVisit(undefined, "2", [1]);
  expect(early.shown).toBe(1);
  expect(reportVisit(early, "2", [1, 2]).shown).toBe(1);
  expect(arrivedSince(early, [1, 2])).toBe(2);
});
