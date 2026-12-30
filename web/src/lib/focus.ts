/** Moves focus on after an action, unless the person already has. The page stays where it is. */
export function moveFocus(from: Element | null, to: HTMLElement | null | undefined, options: FocusOptions = { preventScroll: true }) {
  const now = document.activeElement;
  if (!now || now === document.body || now === from) to?.focus(options);
}
