import { expect, it } from "vitest";
import { diffLines } from "./lineDiff";

const lines = (text: string) => text.split("");
const marks = (a: string, b: string) => { const d = diffLines(lines(a), lines(b))!; return [[...d.removed].sort(), [...d.added].sort()]; };

it("finds the lines that differ", () => {
  expect(marks("abc", "abc")).toEqual([[], []]);
  expect(marks("abc", "aXc")).toEqual([[1], [1]]);
  expect(marks("abc", "abcd")).toEqual([[], [3]]);
  expect(marks("abcd", "bd")).toEqual([[0, 2], []]);
  expect(marks("", "ab")).toEqual([[], [0, 1]]);
  expect(marks("abcabba", "cbabac")[0].length).toBe(3);
});

it("is right about two far changes in a long text", () => {
  const before = Array.from({ length: 4000 }, (_, i) => `line ${i}`), after = [...before];
  after[2] = "new"; after[3990] = "newer";
  expect([...diffLines(before, after)!.added]).toEqual([3990, 2]);
});

it("stays quick and gives up when nearly everything differs", () => {
  const before = Array.from({ length: 40_000 }, (_, i) => `a${i}`), after = before.map((_, i) => `b${i}`);
  const started = performance.now();
  expect(diffLines(before, after)).toBeNull();
  const blank = Array.from({ length: 40_000 }, () => "");
  expect(diffLines(blank, [...blank, "end"])!.added.size).toBe(1);
  expect(performance.now() - started).toBeLessThan(2000);
});
