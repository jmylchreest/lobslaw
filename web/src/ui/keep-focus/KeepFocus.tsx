import { useLayoutEffect, useRef, type FocusEvent, type ReactNode, type RefObject } from "react";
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

interface Held { el: HTMLElement; root: Element; parent: Element; row: Element | undefined; href: string | null; index: number; place: number }

/** Keeps keyboard focus nearby when the control holding it goes. */
export function KeepFocus({ children, fallback }: { children: ReactNode; fallback?: RefObject<HTMLElement | null> }) {
  const root = useRef<HTMLDivElement>(null);
  const held = useRef<Held>(undefined);

  function hold({ target }: FocusEvent<HTMLElement>) {
    if (!target.matches(CONTROLS)) return;
    const row = rows(root.current!).find(item => item.contains(target));
    held.current = {
      el: target, root: root.current!, parent: root.current!.parentElement!, row, href: target.getAttribute("href"),
      index: shown(root.current!, "a[href]").indexOf(target), place: row ? rows(root.current!).indexOf(row) : -1,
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
    let to: HTMLElement | null | undefined;
    if (last.href !== null) {
      // The same link elsewhere, else the one now in its place.
      const links = shown(last.root, "a[href]");
      to = links.find(link => link.getAttribute("href") === last.href) ?? links[last.index] ?? links.at(-1);
    } else if (last.row) {
      // The same row, else the one now in its place.
      const all = rows(last.root);
      const row = last.row.isConnected ? last.row : all[last.place] ?? all.at(-1);
      to = row && shown(row, CONTROLS)[0];
    }
    (to ?? fallback?.current ?? (last.root.isConnected ? heading(last.root) : null) ?? document.getElementById("hearth-main"))?.focus();
  }
  useLayoutEffect(settle);
  // The whole list can go too; look after the redraw.
  useLayoutEffect(() => () => queueMicrotask(settle), []);

  return <div ref={root} className="hb-keep-focus" onFocus={hold} onBlur={release}>{children}</div>;
}
