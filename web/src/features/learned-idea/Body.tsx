import type { MouseEvent } from "react";
import { CodeBlock } from "../../ui/code-block";
import { count, parts } from "./text";

/** A text in full, with changed lines marked and long gaps counted. */
export function Body({ text, marked, gone, anchor }: { text: string; marked?: ReadonlySet<number>; gone?: boolean; anchor?: string }) {
  const rows = parts(text, marked), first = rows.findIndex(row => row.marked);
  return <div className="hb-learned-lines">
    {rows.map((row, i) => <div key={i} id={i === first ? anchor : undefined} tabIndex={i === first && anchor ? -1 : undefined}
      className={row.marked ? gone ? "gone" : "changed" : undefined}>
      {row.marked && <span className="sr-only">{gone ? "Removed or replaced:" : "Changed:"}</span>}
      {row.blank ? <p>{count(row.blank, "blank line")}</p> : <CodeBlock>{row.text || " "}</CodeBlock>}
    </div>)}
  </div>;
}

function go(event: MouseEvent<HTMLAnchorElement>, id: string) {
  event.preventDefault();
  const target = document.getElementById(id);
  target?.focus({ preventScroll: true });
  target?.scrollIntoView({ block: "center" });
}

/** A link that moves to another part of the card. */
export function JumpTo({ to, children }: { to: string; children: string }) {
  return <a className="hb-learned-jump" href={`#${to}`} onClick={event => go(event, to)}>{children}</a>;
}
