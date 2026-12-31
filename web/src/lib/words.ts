const WORDS = ["no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"];

export const numberWord = (n: number) => WORDS[n] ?? String(n);
export const NumberWord = (n: number) => numberWord(n)[0].toUpperCase() + numberWord(n).slice(1);
