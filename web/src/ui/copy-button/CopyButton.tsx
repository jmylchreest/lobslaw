import { useEffect, useRef, useState } from "react";
import { Button } from "../button";

export function CopyButton({ text, label, name }: { text: string; label: string; name: string }) {
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle");
  const timer = useRef<number>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setState("copied");
    } catch {
      setState("failed");
    }
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setState("idle"), 2000);
  }
  const said = state === "copied" ? "Copied" : state === "failed" ? "Copy failed" : "";
  return <>
    <Button label={label} onClick={() => void copy()}>{said || "Copy"}</Button>
    <span className="sr-only" role="status">{said && `${said}: ${name}`}</span>
  </>;
}
