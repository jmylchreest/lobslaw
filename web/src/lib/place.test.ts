import { expect, it } from "vitest";
import { placeAt, placedLine, type Line } from "./place";

const say = (entry: string | undefined, ...words: string[]): Line[] => words.map(text => ({ entry, text }));
const job = say("job", "A job", "One.", "Two."), first = say("first", "Hello", "Done."), second = say("second", "Again", "Done.");
const all = [...job, ...first, ...second];

it("finds a line while the jobs above it are still loading", () => {
  const place = placeAt(all, 3, 40);
  expect(placedLine([...first, ...second], place)).toBe(first[0]);
  expect(placedLine(all, place)).toBe(first[0]);
});

it("keeps to its own message when another says the same", () => {
  for (const [at, line] of [[4, first[1]], [6, second[1]]] as const) {
    const place = placeAt(all, at, 40);
    expect(placedLine([...first, ...second], place)).toBe(line);
    expect(placedLine(all, place)).toBe(line);
  }
});

it("tells repeated lines in one message apart", () => {
  const list = say("list", "Done.", "Next", "Done.", "Last");
  expect(placedLine(list, placeAt([...job, ...list], 5, 0))).toBe(list[2]);
});

it("follows a line down its message as more is added above it", () => {
  const place = placeAt(say("reply", "Start", "End"), 1, 0), longer = say("reply", "Start", "Middle", "End");
  expect(placedLine(longer, place)).toBe(longer[2]);
});

it("falls back to the words, then the number, when its message is not there", () => {
  expect(placedLine(all, { ...placeAt(first, 1, 0), entry: "gone" })?.text).toBe("Done.");
  expect(placedLine(all, { ...placeAt(first, 1, 0), entry: "gone", text: "Gone" })).toBe(all[1]);
  expect(placedLine(first, { ...placeAt(all, 6, 0), entry: "gone", text: "Gone" })).toBeUndefined();
});

it("stays in a message that got shorter", () => {
  expect(placedLine([...say("first", "Hello"), ...second], { ...placeAt(all, 4, 0), text: "Edited" })?.text).toBe("Hello");
});
