import { useLayoutEffect, useRef, type FocusEvent, type ReactNode } from "react";
import "./keep-focus.css";

/** A list whose links can move or go while one has keyboard focus. */
export function KeepFocus({ children }: { children: ReactNode }) {
  const root = useRef<HTMLDivElement>(null);
  const held = useRef<{ link: HTMLElement; to: string | null; index: number }>(undefined);
  const links = () => [...root.current!.querySelectorAll<HTMLElement>("a[href]")];

  function hold({ target }: FocusEvent<HTMLElement>) {
    held.current = { link: target, to: target.getAttribute("href"), index: links().indexOf(target) };
  }
  function release({ target }: FocusEvent<HTMLElement>) {
    // Switching window blurs the link without moving focus.
    if (document.activeElement !== target) held.current = undefined;
  }
  useLayoutEffect(() => {
    const last = held.current;
    if (!last || last.link.isConnected) return;
    held.current = undefined;
    if (document.activeElement !== document.body) return;
    // The same link elsewhere, else the one now in its place, else the page.
    const now = links();
    // A button has no place among the links, so it goes to the page.
    const near = last.index < 0 ? undefined : now[last.index] ?? now.at(-1);
    (now.find(link => link.getAttribute("href") === last.to) ?? near ?? document.getElementById("hearth-main"))?.focus();
  });

  return <div ref={root} className="hb-keep-focus" onFocus={hold} onBlur={release}>{children}</div>;
}
