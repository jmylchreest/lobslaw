import { useLayoutEffect, useRef, useState } from "react";

/** How long newly shown or moved choices ignore presses. */
export const SETTLE_MS = 1000;
export const HELD_WHY = "Just shown or moved, so presses are ignored for a moment.";
/** Small shifts, such as a hover lift, don't count as moving. */
const SLACK_PX = 4;
/** A touch may click this long after it lifts. */
const TOUCH_CLICK_MS = 500;

// When each press now under way began: the pointer, Enter or Space.
const began = new Map<string, number>();
if (typeof window !== "undefined") {
  const start = (by: string, at = performance.now()) => { began.set(by, at); };
  // Deferred, because the click comes just after the release.
  const end = (by: string, after = 0) => {
    const at = began.get(by);
    setTimeout(() => { if (began.get(by) === at) began.delete(by); }, after);
  };
  const answers = (event: KeyboardEvent) => event.key === "Enter" || event.key === " ";
  window.addEventListener("pointerdown", event => { if (!event.button) start("pointer"); }, true);
  for (const type of ["mouseup", "pointercancel"]) window.addEventListener(type, () => end("pointer"), true);
  // A long touch lifts with no mouseup.
  window.addEventListener("pointerup", () => end("pointer", TOUCH_CLICK_MS), true);
  window.addEventListener("keydown", event => {
    if (!answers(event)) return;
    // A held Enter keeps clicking, so repeats count as old.
    if (!event.repeat) start(event.key);
    else if (event.key === "Enter" || !began.has(event.key)) start(event.key, -1);
  }, true);
  window.addEventListener("keyup", event => { if (answers(event)) end(event.key); }, true);
  // Keys let go in another window are never heard.
  window.addEventListener("blur", event => { if (event.target === window) for (const key of ["Enter", " "]) began.delete(key); });
}

/** Holds the buttons in `box` until still for a moment, and again when `shown` changes or they move. */
export function useHeldWhileNew(shown: string) {
  const [free, setFree] = useState<string>();
  const since = useRef(Infinity);
  const box = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    let timer: ReturnType<typeof setTimeout>, place: number[];
    const measure = () => [...box.current?.querySelectorAll("button") ?? []].flatMap(button => {
      const { x, y, width, height } = button.getBoundingClientRect();
      return [x, y, width, height];
    });
    const rest = () => { place = measure(); };
    const moved = () => {
      const now = measure();
      return now.length !== place.length || now.some((n, i) => Math.abs(n - place[i]) > SLACK_PX);
    };
    const hold = () => {
      clearTimeout(timer);
      since.current = Infinity;
      setFree(undefined);
      rest();
      // Time spent in a hidden tab doesn't count.
      if (document.visibilityState === "hidden") return;
      timer = setTimeout(() => {
        if (moved()) return hold();
        since.current = performance.now();
        setFree(shown);
      }, SETTLE_MS);
    };
    const look = () => { if (moved()) hold(); };
    // A page restored from history is shown anew.
    const restored = (event: PageTransitionEvent) => { if (event.persisted) hold(); };
    hold();
    const sizes = new ResizeObserver(look), changes = new MutationObserver(look);
    for (let at: HTMLElement | null = box.current; at; at = at.parentElement) sizes.observe(at);
    changes.observe(document.body, { childList: true, characterData: true, subtree: true });
    // Scrolling is the reader's own doing.
    window.addEventListener("scroll", rest, { capture: true, passive: true });
    window.addEventListener("pageshow", restored);
    document.addEventListener("visibilitychange", hold);
    return () => {
      clearTimeout(timer);
      sizes.disconnect();
      changes.disconnect();
      window.removeEventListener("scroll", rest, true);
      window.removeEventListener("pageshow", restored);
      document.removeEventListener("visibilitychange", hold);
    };
  }, [shown]);
  /** Runs `act` only for a press that began after the hold ended. */
  const guard = <A extends unknown[]>(act: (...args: A) => void) => (...args: A) => {
    if (Math.min(performance.now(), ...began.values()) >= since.current) act(...args);
  };
  return { fresh: free !== shown, guard, box };
}
