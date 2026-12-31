import { expect, it } from "vitest";
import { oneLine, reveal, revealProse } from "./hiddenText";

const coded = (point: number) => `a\\u{${point.toString(16)}}b`;

it("shows hidden, blank and unusual space characters as codes", () => {
  for (const point of [0xd, 0xad, 0x34f, 0x115f, 0x1160, 0x1680, 0x17b4, 0x17b5, 0x2028, 0x2800, 0x3164, 0xffa0, 0xfe00, 0xfe0f, 0xe0100, 0xe01ef, 0xa0, 0x2003, 0x202f, 0x205f, 0x3000, 0x200b, 0x200d, 0x202e]) {
    expect(reveal(`a${String.fromCodePoint(point)}b`), point.toString(16)).toBe(coded(point));
  }
  expect(reveal("Zoë, 東京, مرحبا\n\tok")).toBe("Zoë, 東京, مرحبا\n\tok");
});

it("leaves ordinary writing alone in prose", () => {
  // Emoji, unbroken spaces, Persian and Devanagari joiners, and a joined emoji.
  for (const text of ["⚠️ Email the café’s 10\u00a0€ quote ❤️", "می\u200cخواهم", "क्\u200dष", "👩\u200d💻 🏳️\u200d🌈 👋🏽\u200d🔬", "1️⃣"]) {
    expect(revealProse(text)).toBe(text);
    expect(reveal(text)).toContain("\\u{");
  }
  for (const point of [0x200b, 0x200c, 0x200d, 0xfe0f, 0x2800, 0x202e]) expect(revealProse(`a${String.fromCodePoint(point)}b`), point.toString(16)).toBe(coded(point));
});

it("shows a tall stack of marks as codes, and leaves ordinary accents", () => {
  expect(reveal("e\u0301 a")).toBe("e\u0301 a");
  expect(reveal("a\u0301\u0301\u0301\u0301")).toBe("a\\u{301}\\u{301}\\u{301}\\u{301}");
});

it("keeps a one-line value on one line", () => {
  expect(oneLine("a.txt\nfile:write b\tc")).toBe("a.txt\\nfile:write b\\tc");
});
