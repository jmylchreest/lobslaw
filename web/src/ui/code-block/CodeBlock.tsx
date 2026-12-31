import "./code-block.css";

// Characters that hide or reorder text, and line breaks in one-line values.
const HIDDEN = /[\p{Cf}\p{Zl}\p{Zp}\u0000-\u0008\u000b-\u001f\u007f-\u009f]/gu;
const code = (char: string) => `\\u{${char.codePointAt(0)!.toString(16)}}`;

export const reveal = (text: string) => text.replace(HIDDEN, code);
export const oneLine = (text: string) => reveal(text).replace(/\n/g, "\\n").replace(/\t/g, "\\t");

/** Text exactly as it is, wrapped and never cut off. */
export function CodeBlock({ children }: { children: string }) {
  return <pre className="hb-code-block" dir="ltr">{children}</pre>;
}
