import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { currentTheme, readThemePreference, setThemePreference, subscribeTheme, THEME_STORAGE_KEY } from "./hearthTheme";

let stored: Map<string, string>;
let dark: boolean;
let schemeListeners: Set<() => void>;

beforeEach(() => {
  stored = new Map();
  dark = false;
  schemeListeners = new Set();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => void stored.set(key, value),
    removeItem: (key: string) => void stored.delete(key),
  });
  vi.stubGlobal("window", {
    matchMedia: () => ({
      get matches() { return dark; },
      addEventListener: (_: string, listener: () => void) => schemeListeners.add(listener),
      removeEventListener: (_: string, listener: () => void) => schemeListeners.delete(listener),
    }),
    addEventListener: () => {},
    removeEventListener: () => {},
  });
});
afterEach(() => {
  setThemePreference("system");
  vi.unstubAllGlobals();
});

it("follows the device by default", () => {
  expect(readThemePreference()).toBe("system");
  expect(currentTheme()).toBe("light");
  dark = true;
  expect(currentTheme()).toBe("dark");
});

it("keeps an explicit choice whatever the device does, and System clears it", () => {
  setThemePreference("dark");
  expect(stored.get(THEME_STORAGE_KEY)).toBe("dark");
  expect(currentTheme()).toBe("dark");
  setThemePreference("light");
  dark = true;
  expect(currentTheme()).toBe("light");
  setThemePreference("system");
  expect(stored.has(THEME_STORAGE_KEY)).toBe(false);
  expect(currentTheme()).toBe("dark");
});

it("ignores a stored value it doesn't know", () => {
  stored.set(THEME_STORAGE_KEY, "sepia");
  expect(readThemePreference()).toBe("system");
});

it("falls back to System when storage can't be read, and keeps a choice for the session when it can't be written", () => {
  vi.stubGlobal("localStorage", {
    getItem: () => { throw new Error("denied"); },
    setItem: () => { throw new Error("denied"); },
    removeItem: () => { throw new Error("denied"); },
  });
  expect(readThemePreference()).toBe("system");
  expect(() => setThemePreference("dark")).not.toThrow();
  expect(readThemePreference()).toBe("dark");
});

it("tells subscribers when the device changes scheme or the choice changes, and stops when unsubscribed", () => {
  const change = vi.fn();
  const unsubscribe = subscribeTheme(change);
  dark = true;
  for (const listener of schemeListeners) listener();
  expect(change).toHaveBeenCalledTimes(1);
  expect(currentTheme()).toBe("dark");
  setThemePreference("light");
  expect(change).toHaveBeenCalledTimes(2);
  unsubscribe();
  expect(schemeListeners.size).toBe(0);
  setThemePreference("dark");
  expect(change).toHaveBeenCalledTimes(2);
});
