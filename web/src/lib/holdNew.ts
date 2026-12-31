import { useLayoutEffect, useRef, useState } from "react";

/** How long newly shown or moved choices ignore presses. */
export const SETTLE_MS = 1000;
export const HELD_WHY = "Just shown or moved, so presses are ignored for a moment.";
/** Small shifts, such as a hover lift, don't count as moving. */
const SLACK_PX = 4;
const far = (a: number[], b: number[]) => a.length !== b.length || a.some((n, i) => Math.abs(n - b[i]) > SLACK_PX);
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
  // A Mac says nothing when a key pressed with Command is let go.
  const withCommand = new Set<string>();
  window.addEventListener("pointerdown", event => { if (!event.button) start("pointer"); }, true);
  for (const type of ["mouseup", "pointercancel"]) window.addEventListener(type, () => end("pointer"), true);
  // A long touch lifts with no mouseup.
  window.addEventListener("pointerup", () => end("pointer", TOUCH_CLICK_MS), true);
  window.addEventListener("keydown", event => {
    if (!answers(event)) return;
    if (event.metaKey) withCommand.add(event.key);
    // A held Enter keeps clicking, so repeats count as old.
    if (!event.repeat) start(event.key);
    else if (event.key === "Enter" || !began.has(event.key)) start(event.key, -1);
  }, true);
  window.addEventListener("keyup", event => {
    if (answers(event)) end(event.key);
    if (event.key !== "Meta") return;
    withCommand.forEach(key => end(key));
    withCommand.clear();
  }, true);
  // Keys let go in another window are never heard.
  window.addEventListener("blur", event => { if (event.target === window) for (const key of ["Enter", " "]) began.delete(key); });
}

/** Holds the buttons in `box` until still for a moment, and again when `shown` changes or they move. */
export function useHeldWhileNew(shown: string) {
  const [free, setFree] = useState<string>();
  const since = useRef(Infinity);
  const box = useRef<HTMLDivElement>(null);
  const check = useRef(() => {});
  useLayoutEffect(() => {
    let timer: ReturnType<typeof setTimeout>, seen: number[], laid: number[];
    // Where each button is on screen, and within whatever scrolls.
    const measure = () => {
      let left = 0, top = 0;
      for (let at: HTMLElement | null = box.current; at; at = at.parentElement) {
        left += at.scrollLeft;
        top += at.scrollTop;
      }
      const all = [...box.current?.querySelectorAll("button") ?? []].map(button => button.getBoundingClientRect());
      return [all.flatMap(({ x, y, width, height }) => [x, y, width, height]), all.flatMap(({ x, y, width, height }) => [x + left, y + top, width, height])];
    };
    const moved = () => {
      const [onScreen, within] = measure();
      const shifted = far(onScreen, seen), relaid = far(within, laid);
      // One without the other is only scrolling, the reader's own doing.
      if (shifted && !relaid) seen = onScreen;
      if (relaid && !shifted) laid = within;
      return shifted && relaid;
    };
    const hold = () => {
      clearTimeout(timer);
      since.current = Infinity;
      setFree(undefined);
      [seen, laid] = measure();
      // Time spent in a hidden tab doesn't count.
      if (document.visibilityState === "hidden") return;
      timer = setTimeout(() => {
        if (moved()) return hold();
        since.current = performance.now();
        setFree(shown);
      }, SETTLE_MS);
    };
    const look = check.current = () => { if (moved()) hold(); };
    // A page restored from history is shown anew.
    const restored = (event: PageTransitionEvent) => { if (event.persisted) hold(); };
    hold();
    const sizes = new ResizeObserver(look), changes = new MutationObserver(look);
    for (let at: HTMLElement | null = box.current; at; at = at.parentElement) sizes.observe(at);
    changes.observe(document.body, { childList: true, characterData: true, subtree: true });
    window.addEventListener("pageshow", restored);
    document.addEventListener("visibilitychange", hold);
    return () => {
      clearTimeout(timer);
      sizes.disconnect();
      changes.disconnect();
      window.removeEventListener("pageshow", restored);
      document.removeEventListener("visibilitychange", hold);
    };
  }, [shown]);
  /** Runs `act` only for a press that began after the hold ended. */
  const guard = <A extends unknown[]>(act: (...args: A) => void) => (...args: A) => {
    check.current();
    if (Math.min(performance.now(), ...began.values()) >= since.current) act(...args);
  };
  return { fresh: free !== shown, guard, box };
}
