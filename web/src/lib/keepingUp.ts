import { useEffect, useRef } from "react";

/** Reads on opening, on coming back, and now and then. */
export function useKeepingUp(read: () => void, every = 30_000) {
  const latest = useRef(read);
  latest.current = read;
  useEffect(() => {
    const again = () => { if (!document.hidden) latest.current(); };
    again();
    const timer = setInterval(again, every);
    window.addEventListener("focus", again);
    document.addEventListener("visibilitychange", again);
    return () => {
      clearInterval(timer);
      window.removeEventListener("focus", again);
      document.removeEventListener("visibilitychange", again);
    };
  }, [every]);
}
