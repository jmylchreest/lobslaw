import { useLayoutEffect, useRef, type ReactNode, type RefObject } from "react";
import { moveFocus } from "../../lib/focus";

/** Controls that may go. If one had focus, `back` gets it. */
export function Extras({ back, children }: { back: RefObject<HTMLElement | null>; children: ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const held = box.current!;
    return () => { if (held.contains(document.activeElement)) queueMicrotask(() => moveFocus(null, back.current)); };
  }, [back]);
  return <div ref={box} style={{ display: "contents" }}>{children}</div>;
}
