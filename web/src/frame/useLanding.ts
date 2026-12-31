import { useEffect, useLayoutEffect, useRef } from "react";
import { useNavigationType, type Location } from "react-router-dom";
import { landOnHeading, leaveHeading } from "../lib/focus";

// Phones scroll this, wider windows the document.
const phonePane = () => document.getElementById("root")!;

/** Opens a new page at its top, and at its heading if the old page took the focus with it. */
export function useLanding({ key, pathname }: Location) {
  const at = useRef({ key, pathname }), waiting = useRef(false), held = useRef<Element>(null), places = useRef(new Map<string, number>());
  // Read while the old page is still there.
  if (at.current.key !== key) {
    places.current.set(at.current.key, phonePane().scrollTop);
    if (at.current.pathname !== pathname) waiting.current ||= document.activeElement !== document.body;
    at.current = { key, pathname };
    held.current = document.activeElement;
  }
  const back = useNavigationType() === "POP";
  useLayoutEffect(() => {
    if (!back) {
      document.documentElement.scrollTo({ top: 0, behavior: "instant" });
      phonePane().scrollTo({ top: 0, behavior: "instant" });
    } else if ([held.current, document.body].includes(document.activeElement)) {
      // Browsers don't return a pane to its place. Pages that place focus scroll too.
      phonePane().scrollTo({ top: places.current.get(key) ?? 0, behavior: "instant" });
    }
  }, [pathname]);
  useEffect(() => {
    if (!waiting.current) return;
    const lost = () => document.activeElement === document.body;
    if (!lost()) {
      waiting.current = false;
      return;
    }
    const done = new AbortController();
    // Headings can come late, or be replaced once the page has loaded.
    const changes = new MutationObserver(() => { if (lost()) landOnHeading(); });
    const stop = () => {
      waiting.current = false;
      leaveHeading();
      changes.disconnect();
      done.abort();
    };
    landOnHeading();
    changes.observe(document.body, { childList: true, subtree: true });
    document.addEventListener("pointerdown", stop, { signal: done.signal });
    document.addEventListener("focusin", event => { if (!(event.target as Element).matches("main h1")) stop(); }, { signal: done.signal });
    return () => {
      leaveHeading();
      changes.disconnect();
      done.abort();
    };
  }, [pathname]);
}
