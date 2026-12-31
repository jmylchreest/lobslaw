import { useCallback, useLayoutEffect, useRef } from "react";
import { useLocation } from "react-router-dom";

/** The router numbers each visit, and keeps the number when it rewrites one. */
const visit = () => (window.history.state as { idx?: number } | null)?.idx;

/** Asks whether this visit to the page is still the one open. */
export function useOpenPage() {
  const { pathname } = useLocation();
  const mounted = useRef(false), at = useRef<number>(undefined);
  useLayoutEffect(() => {
    mounted.current = true;
    at.current = visit();
    return () => { mounted.current = false; };
  }, []);
  // The address changes before the page it leaves is taken down.
  return useCallback(() => mounted.current && visit() === at.current && window.location.pathname === pathname, [pathname]);
}
