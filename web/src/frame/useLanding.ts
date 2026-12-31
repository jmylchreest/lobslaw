import { useEffect, useLayoutEffect, useRef } from "react";
import { useNavigationType } from "react-router-dom";
import { landOnHeading, leaveHeading } from "../lib/focus";

/** Opens a new page at its top, and at its heading if the old page took the focus with it. */
export function useLanding(pathname: string) {
  const at = useRef(pathname), waiting = useRef(false);
  // Read while the old page is still there.
  if (at.current !== pathname) {
    at.current = pathname;
    waiting.current ||= document.activeElement !== document.body;
  }
  const back = useNavigationType() === "POP";
  useLayoutEffect(() => {
    // Phones scroll the root, wider windows the document.
    if (!back) for (const pane of [document.documentElement, document.getElementById("root")]) pane?.scrollTo({ top: 0, behavior: "instant" });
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
