import { useSyncExternalStore } from "react";

/** Saved in this browser, like the theme. Both start on. */
const keys = { followClock: "hob-scenery-clock", moving: "hob-scenery-motion" };
type Setting = keyof typeof keys;

const listeners = new Set<() => void>();
// Used when the browser refuses storage.
const unsaved = new Map<Setting, boolean>();

function read(setting: Setting) {
  try {
    return unsaved.get(setting) ?? localStorage.getItem(keys[setting]) !== "off";
  } catch {
    return true;
  }
}

function save(setting: Setting, on: boolean) {
  try {
    if (on) localStorage.removeItem(keys[setting]);
    else localStorage.setItem(keys[setting], "off");
    unsaved.delete(setting);
  } catch {
    unsaved.set(setting, on);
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

const useSetting = (setting: Setting) => useSyncExternalStore(subscribe, () => read(setting), () => true);

export const useScenerySettings = () => ({
  followClock: useSetting("followClock"),
  moving: useSetting("moving"),
  setFollowClock: (on: boolean) => save("followClock", on),
  setMoving: (on: boolean) => save("moving", on),
});
