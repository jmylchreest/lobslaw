import { useCallback, useLayoutEffect, useRef } from "react";
import { useLocation } from "react-router-dom";

/** Asks whether this page is still the one open. */
export function useOpenPage() {
  const { pathname } = useLocation();
  const mounted = useRef(true);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  // The address changes before the page it leaves is taken down.
  return useCallback(() => mounted.current && window.location.pathname === pathname, [pathname]);
}
