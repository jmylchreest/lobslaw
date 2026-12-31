import { useSyncExternalStore } from "react";

export const themePreferences = ["system", "light", "dark"] as const;
export type ThemePreference = typeof themePreferences[number];
export type Theme = Exclude<ThemePreference, "system">;

/** Stored per browser, like the Today's brief preference. */
export const THEME_STORAGE_KEY = "hob-theme";
const DARK_SCHEME = "(prefers-color-scheme: dark)";

const listeners = new Set<() => void>();
// Holds the choice for this session when the browser refuses storage.
let unsaved: ThemePreference | undefined;

const isPreference = (value: unknown): value is ThemePreference => themePreferences.includes(value as ThemePreference);

export function readThemePreference(): ThemePreference {
  if (unsaved) return unsaved;
  try {
    const stored = localStorage.getItem(THEME_STORAGE_KEY);
    return isPreference(stored) ? stored : "system";
  } catch {
    return "system";
  }
}

export function setThemePreference(preference: ThemePreference) {
  try {
    if (preference === "system") localStorage.removeItem(THEME_STORAGE_KEY);
    else localStorage.setItem(THEME_STORAGE_KEY, preference);
    unsaved = undefined;
  } catch {
    unsaved = preference;
  }
  for (const listener of listeners) listener();
}

export const resolveTheme = (preference: ThemePreference, systemDark: boolean): Theme =>
  preference === "system" ? (systemDark ? "dark" : "light") : preference;

/** Calls back when the choice changes here or in another tab, or when the device switches scheme. */
export function subscribeTheme(change: () => void) {
  listeners.add(change);
  const scheme = window.matchMedia(DARK_SCHEME);
  const storage = (event: StorageEvent) => { if (event.key === THEME_STORAGE_KEY || event.key === null) change(); };
  scheme.addEventListener("change", change);
  window.addEventListener("storage", storage);
  return () => {
    listeners.delete(change);
    scheme.removeEventListener("change", change);
    window.removeEventListener("storage", storage);
  };
}

export const currentTheme = () => resolveTheme(readThemePreference(), window.matchMedia(DARK_SCHEME).matches);

/** The theme to render, from the stored choice and, on System, the device's scheme. Server rendering assumes light. */
export function useHearthTheme() {
  const preference = useSyncExternalStore(subscribeTheme, readThemePreference, () => "system" as const);
  const theme = useSyncExternalStore(subscribeTheme, currentTheme, () => "light" as const);
  return { preference, theme, setPreference: setThemePreference };
}
