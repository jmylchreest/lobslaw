const box = (root: Element | null | undefined) => root?.querySelector<HTMLTextAreaElement>(".composer textarea");

/** Focuses the message box, or a stand-in while it loads. */
export function focusComposer(root: Element | null, fallback: HTMLElement | null) {
  const now = box(root);
  if (now) {
    now.focus();
    return () => {};
  }
  fallback?.focus();
  const watch = new MutationObserver(() => {
    const found = box(root);
    if (!found) return;
    watch.disconnect();
    // Someone who has since moved on keeps their place.
    if (document.activeElement === fallback) found.focus();
  });
  if (root) watch.observe(root, { childList: true, subtree: true });
  return () => watch.disconnect();
}

/** Rescues focus from a vanishing control, without raising touch keyboards. */
export function toComposer(from: Element | null | undefined) {
  if (!from) return;
  const touch = window.matchMedia("(pointer: coarse)").matches;
  from.closest(".chat")?.querySelector<HTMLElement>(touch ? ".thread" : ".composer textarea")?.focus();
}
