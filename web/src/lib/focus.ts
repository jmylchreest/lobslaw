/** A new page's heading, focused until the page or the person moves on. */
let landed: Element | null = null;

/** Moves focus on after an action, unless the person already has. The page stays where it is. */
export function moveFocus(from: Element | null, to: HTMLElement | null | undefined, options: FocusOptions = { preventScroll: true }) {
  const now = document.activeElement;
  if (!now || now === document.body || now === from || now === landed) to?.focus(options);
}

export const pageHeading = () => document.querySelector<HTMLElement>("main h1");

/** Focuses the page's heading. Anything the page focuses itself still wins. */
export function landOnHeading() {
  const heading = pageHeading();
  moveFocus(null, heading);
  landed = heading;
}

export function leaveHeading() {
  landed = null;
}
