import { useSyncExternalStore } from "react";

/** Saved in this browser, like the theme. The panel starts open. */
const KEY = "hob-chat-panel";
/** Narrower than this, the page beside the panel gets cramped. */
export const PANEL_FITS = "(min-width: 1180px)";

const listeners = new Set<() => void>();
// Used when the browser refuses storage.
let unsaved: boolean | undefined;

export function readPanelOpen() {
  try {
    return unsaved ?? localStorage.getItem(KEY) !== "closed";
  } catch {
    return true;
  }
}

export function setPanelOpen(open: boolean) {
  try {
    if (open) localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, "closed");
    unsaved = undefined;
  } catch {
    unsaved = open;
  }
  for (const listener of listeners) listener();
}

function subscribe(change: () => void) {
  listeners.add(change);
  window.addEventListener("storage", change);
  return () => {
    listeners.delete(change);
    window.removeEventListener("storage", change);
  };
}

function watchWidth(change: () => void) {
  const query = window.matchMedia(PANEL_FITS);
  query.addEventListener("change", change);
  return () => query.removeEventListener("change", change);
}

export const usePanelOpen = () => useSyncExternalStore(subscribe, readPanelOpen, () => true);
export const usePanelFits = () => useSyncExternalStore(watchWidth, () => window.matchMedia(PANEL_FITS).matches, () => false);
