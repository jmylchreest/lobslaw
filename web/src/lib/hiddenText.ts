// Characters that hide, blank or reorder text, and odd line breaks and spaces.
export const HIDDEN = /[\p{Cf}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}\u0000-\u0008\u000b-\u001f\u007f-\u009f\u00a0\u1680\u2000-\u200a\u202f\u205f\u2800\u3000]/gu;
// Marks stacked deep enough to spill over other lines.
const STACKED = /\p{M}{4,}/gu;
// A letter or mark of a script that uses joiners.
const JOINED = `(?=[\\p{L}\\p{M}])[${"Arab Syrc Nkoo Adlm Deva Beng Guru Gujr Orya Taml Telu Knda Mlym Sinh Mymr Khmr Mong".split(" ").map(script => `\\p{scx=${script}}`).join("")}]`;
// Unbroken spaces, emoji styling and sequences, and joiners between letters.
const USUAL = new RegExp([
  "\\u00a0",
  "(?<=\\p{Extended_Pictographic})\\ufe0f",
  "(?<=[0-9#*])\\ufe0f(?=\\u20e3)",
  "(?<=\\p{Extended_Pictographic}[\\p{Emoji_Modifier}\\ufe0f]?)\\u200d(?=\\p{Extended_Pictographic})",
  `(?<=${JOINED})[\\u200c\\u200d](?=${JOINED})`,
].join("|"), "uy");
const code = (char: string) => `\\u{${char.codePointAt(0)!.toString(16)}}`;
const usual = (text: string, at: number) => { USUAL.lastIndex = at; return USUAL.test(text); };
const stacks = (text: string) => text.replace(STACKED, run => [...run].map(code).join(""));

/** For exactly what will run: every hidden character shows. */
export const reveal = (text: string) => stacks(text.replace(HIDDEN, code));
/** For writing: what ordinary writing uses is left alone. */
export const revealProse = (text: string) => stacks(text.replace(HIDDEN, (char, at: number) => usual(text, at) ? char : code(char)));
export const oneLine = (text: string, show = reveal) => show(text).replace(/\n/g, "\\n").replace(/\t/g, "\\t");
