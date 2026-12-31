const WORDS = ["no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"];

export const numberWord = (n: number) => WORDS[n] ?? String(n);
export const NumberWord = (n: number) => numberWord(n)[0].toUpperCase() + numberWord(n).slice(1);

/** What fits in this many UTF-8 bytes, cut on a whole character. */
export const cutToBytes = (text: string, max: number) => text.slice(0, new TextEncoder().encodeInto(text, new Uint8Array(max)).read);
