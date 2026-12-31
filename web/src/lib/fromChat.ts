import { useLayoutEffect, useState } from "react";
import { moveFocus } from "./focus";

/** Review pressed in the chat panel moves the reader to the page's heading. */
export function useHeadingFromChat(to: string) {
  // Read while drawing, before the pressed link can go.
  const [pressed] = useState(() => typeof document !== "undefined" && document.activeElement?.closest(".hb-chat-panel") && document.activeElement.getAttribute("href") === to ? document.activeElement : null);
  useLayoutEffect(() => {
    const heading = pressed && document.querySelector<HTMLElement>("#hearth-main h1");
    if (!heading) return;
    heading.tabIndex = -1;
    moveFocus(pressed, heading);
  }, [pressed]);
}
