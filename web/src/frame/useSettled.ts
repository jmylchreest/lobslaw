import { useEffect, useState } from "react";

/** Gives late answers up to a second, so they don't move the first page. */
export function useSettled(open: boolean, answered: boolean) {
  const [waited, setWaited] = useState(false);
  useEffect(() => {
    if (!open) return;
    const timer = setTimeout(() => setWaited(true), 1000);
    return () => clearTimeout(timer);
  }, [open]);
  return answered || waited;
}
