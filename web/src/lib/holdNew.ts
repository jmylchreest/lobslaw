import { useLayoutEffect, useRef, useState } from "react";

/** How long a newly shown request ignores presses. */
export const SETTLE_MS = 1000;
export const HELD_WHY = "Just shown, so presses are ignored for a moment.";

// When the press now under way began.
let pressed: number | undefined;
if (typeof window !== "undefined") {
  const began = () => { pressed = performance.now(); };
  // Deferred, because the click comes just after the release.
  const ended = () => setTimeout(() => { pressed = undefined; });
  window.addEventListener("pointerdown", began, true);
  window.addEventListener("keydown", event => {
    // A held Enter keeps clicking, so repeats count as old.
    if (event.key === "Enter") pressed = event.repeat ? -1 : performance.now();
    else if (event.key === " " && !event.repeat) began();
  }, true);
  for (const type of ["mouseup", "keyup", "pointercancel"]) window.addEventListener(type, ended, true);
}

/** Holds choices while `shown` is new, changed or back in view. */
export function useHeldWhileNew(shown: string) {
  const [free, setFree] = useState<string>();
  const since = useRef(0);
  useLayoutEffect(() => {
    let timer: ReturnType<typeof setTimeout>;
    const hold = () => {
      clearTimeout(timer);
      setFree(undefined);
      // Time spent in a hidden tab doesn't count.
      if (document.visibilityState === "hidden") return;
      timer = setTimeout(() => { since.current = performance.now(); setFree(shown); }, SETTLE_MS);
    };
    // A page restored from history is shown anew.
    const restored = (event: PageTransitionEvent) => { if (event.persisted) hold(); };
    hold();
    window.addEventListener("pageshow", restored);
    document.addEventListener("visibilitychange", hold);
    return () => { clearTimeout(timer); window.removeEventListener("pageshow", restored); document.removeEventListener("visibilitychange", hold); };
  }, [shown]);
  const fresh = free !== shown;
  /** Runs `act` only for a press that began after the hold ended. */
  const guard = <A extends unknown[]>(act: (...args: A) => void) => (...args: A) => {
    if (!fresh && !(pressed !== undefined && pressed < since.current)) act(...args);
  };
  return { fresh, guard };
}
