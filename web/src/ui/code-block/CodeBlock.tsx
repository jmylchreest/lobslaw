import "./code-block.css";

/** Text exactly as it is, wrapped and never cut off. */
export function CodeBlock({ children }: { children: string }) {
  return <pre className="hb-code-block" dir="ltr">{children}</pre>;
}
