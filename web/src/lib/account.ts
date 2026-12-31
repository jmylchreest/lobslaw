const LEFT = "lobslaw:account-left";

/** Runs whenever the account signed in here changes or ends. */
export function onAccountLeft(forget: () => void) {
  if (typeof window === "undefined") return () => {};
  window.addEventListener(LEFT, forget);
  return () => window.removeEventListener(LEFT, forget);
}

export const accountLeft = () => { window.dispatchEvent(new Event(LEFT)); };
