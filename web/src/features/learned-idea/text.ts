import { describeEmbeddedSchedules } from "../../lib/scheduleReceiptTime";
import { reveal } from "../../lib/hiddenText";

// Spaces, and letters that draw as nothing.
const BLANK = /^[\s\u2800\u3164\uffa0\u115f\u1160]*$/;
const GAP = 6;

export const count = (n: number, thing: string) => `${n.toLocaleString("en-GB")} ${thing}${n === 1 ? "" : "s"}`;
export const linesOf = (text: string) => text.replace(/\n$/, "").split("\n");
const show = (line: string) => line.split(/([^\S\n]{200,})/).map((part, i) => i % 2 ? ` [${count(part.length, "space")}] ` : reveal(describeEmbeddedSchedules(part))).join("");

export interface Part { blank?: number; text: string; marked: boolean }

/** Groups lines so a long blank gap takes one row. */
export function parts(body: string, marked?: ReadonlySet<number>): Part[] {
  const lines = linesOf(body), out: Part[] = [];
  let open: string[] = [], isMarked = false;
  const close = () => { if (open.length) out.push({ text: open.join("\n"), marked: isMarked }); open = []; };
  for (let i = 0; i < lines.length;) {
    let end = i;
    while (end < lines.length && BLANK.test(lines[end])) end++;
    if (end - i >= GAP) {
      close();
      out.push({ blank: end - i, text: "", marked: Array.from({ length: end - i }, (_, n) => i + n).some(n => marked?.has(n)) });
      i = end;
      continue;
    }
    const now = !!marked?.has(i);
    if (now !== isMarked) close();
    isMarked = now;
    open.push(show(lines[i++]));
  }
  close();
  return out;
}

/** The same, for text outside a code box. */
export const prose = (text: string) => parts(text).map(part => part.blank ? `[${count(part.blank, "blank line")}]` : part.text).join("\n");
