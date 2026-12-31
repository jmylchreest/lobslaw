import { useLayoutEffect, useRef, type FocusEvent, type ReactNode, type RefObject } from "react";
import { moveFocus } from "../../lib/focus";
import "./keep-focus.css";

const CONTROLS = "a[href], button, summary";

const shown = (root: Element, selector: string) =>
  [...root.querySelectorAll<HTMLElement>(selector)].filter(el => el.checkVisibility?.() ?? true);
// Outermost list items only, so lists inside a row don't count.
const rows = (root: Element) => [...root.querySelectorAll("li")].filter(row => !row.parentElement!.closest("li"));

function heading(root: Element) {
  const title = root.closest("section")?.querySelector("h2");
  if (title) title.tabIndex = -1;
  return title;
}

interface Held {
  el: HTMLElement; root: Element; parent: Element; href: string | null; index: number;
  /** Its row, the rows after it, then the rows before, nearest first. */
  rows: Element[];
}

/** Keeps keyboard focus nearby when the control holding it goes. */
export function KeepFocus({ children, fallback }: { children: ReactNode; fallback?: RefObject<HTMLElement | null> }) {
  const root = useRef<HTMLDivElement>(null);
  const held = useRef<Held>(undefined);

  function hold({ target }: FocusEvent<HTMLElement>) {
    if (!target.matches(CONTROLS)) return;
    const all = rows(root.current!), at = all.findIndex(row => row.contains(target));
    held.current = {
      el: target, root: root.current!, parent: root.current!.parentElement!, href: target.getAttribute("href"),
      index: shown(root.current!, "a[href]").indexOf(target), rows: at < 0 ? [] : [...all.slice(at), ...all.slice(0, at).reverse()],
    };
  }
  function release({ target }: FocusEvent<HTMLElement>) {
    // Switching window blurs the control without moving focus.
    if (document.activeElement !== target) held.current = undefined;
  }
  function settle() {
    const last = held.current;
    if (!last || last.el.isConnected) return;
    held.current = undefined;
    // A whole page leaving is for the router to handle.
    if (!last.parent.isConnected || document.activeElement !== document.body) return;
    // The same link elsewhere, else the nearest row still here, else the link now in its place.
    const links = last.href === null ? [] : shown(last.root, "a[href]"), row = last.rows.find(row => row.isConnected);
    const to = links.find(link => link.getAttribute("href") === last.href)
      ?? (last.rows.length ? row && shown(row, CONTROLS).find(el => !el.closest("[data-no-autofocus]")) : links[last.index] ?? links.at(-1));
    moveFocus(null, to ?? fallback?.current ?? (last.root.isConnected ? heading(last.root) : null) ?? document.getElementById("hearth-main"));
  }
  useLayoutEffect(settle);
  // The whole list can go too; look after the redraw.
  useLayoutEffect(() => () => queueMicrotask(settle), []);

  return <div ref={root} className="hb-keep-focus" onFocus={hold} onBlur={release}>{children}</div>;
}
