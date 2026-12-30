/** Moves focus on after an action, unless the person already has. */
export function moveFocus(from: Element | null, to: HTMLElement | null | undefined) {
  const now = document.activeElement;
  if (!now || now === document.body || now === from) to?.focus();
}
