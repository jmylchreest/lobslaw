import { useLayoutEffect, type RefObject } from "react";

/** Where the house stands, down the scenery's 900-unit drawing. */
const HOUSE_BASE = 656 / 900;
/** How far the roof and chimney rise above the base. */
const HOUSE_HEIGHT = 170 / 900;

/** Slides the scenery so the house stands at the foot of this element. */
export function useHousePlace(ground: RefObject<HTMLElement | null>, longTitle = false) {
  // Placed before the first paint, and let go before the page does.
  useLayoutEffect(() => {
    const element = ground.current, main = element?.closest("main"), root = document.documentElement;
    if (!element || !main) return;
    function place() {
      const picture = document.querySelector(".hb-scenery > svg"), frame = picture?.parentElement?.getBoundingClientRect();
      if (!picture || !frame) return;
      const box = picture.getBoundingClientRect();
      const lifted = parseFloat(root.style.getPropertyValue("--scene-lift")) || 0;
      // The page may scroll on the window or on an element above this one.
      let scrolled = 0;
      for (let above = element!.parentElement; above; above = above.parentElement) scrolled += above.scrollTop;
      const top = box.top + lifted - frame.top;
      const wanted = top + box.height * HOUSE_BASE - (element!.getBoundingClientRect().bottom + scrolled - frame.top);
      // Lower than this would show the picture's top edge. Below, the ground colour carries on.
      const lift = `${Math.round(Math.max(wanted, top))}px`;
      if (root.style.getPropertyValue("--scene-lift") !== lift) root.style.setProperty("--scene-lift", lift);
      const head = longTitle ? main!.querySelector(".hb-page-head > div") : null;
      const roof = box.top + lifted - parseFloat(lift) - frame.top + box.height * (HOUSE_BASE - HOUSE_HEIGHT);
      root.toggleAttribute("data-house-hidden", !!head && head.getBoundingClientRect().bottom + scrolled - frame.top > roof);
    }
    const sizes = new ResizeObserver(place);
    // Anything before the ground can move it by changing size.
    function watch() {
      for (const target of [document.body, element!]) sizes.observe(target);
      for (let node: Element | null = element; node && node !== main; node = node.parentElement)
        for (let before = node.previousElementSibling; before; before = before.previousElementSibling) sizes.observe(before);
    }
    const added = new MutationObserver(() => { watch(); place(); });
    added.observe(main, { childList: true, subtree: true });
    watch();
    place();
    window.addEventListener("resize", place);
    return () => {
      sizes.disconnect();
      added.disconnect();
      window.removeEventListener("resize", place);
      root.style.removeProperty("--scene-lift");
      root.removeAttribute("data-house-hidden");
    };
  }, [ground, longTitle]);
}
