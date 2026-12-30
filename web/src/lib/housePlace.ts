import { useEffect, type RefObject } from "react";

/** Where the house stands, down the scenery's 900-unit drawing. */
const HOUSE_BASE = 656 / 900;

/** Slides the scenery so the house stands at the foot of this element. */
export function useHousePlace(ground: RefObject<HTMLElement | null>) {
  function place() {
    const picture = document.querySelector(".hb-scenery > svg")?.getBoundingClientRect(), element = ground.current;
    if (!picture || !element) return;
    const root = document.documentElement;
    const lifted = parseFloat(root.style.getPropertyValue("--scene-lift")) || 0;
    const base = picture.top + lifted + picture.height * HOUSE_BASE;
    const lift = `${Math.round(base - element.getBoundingClientRect().bottom - window.scrollY)}px`;
    if (root.style.getPropertyValue("--scene-lift") !== lift) root.style.setProperty("--scene-lift", lift);
  }
  // Words above can change length and move it.
  useEffect(place);
  useEffect(() => {
    const watch = new ResizeObserver(place);
    const above = ground.current?.closest("main")?.querySelectorAll("header, [role=status]") ?? [];
    for (const element of [document.body, ground.current, ...above]) if (element) watch.observe(element);
    window.addEventListener("resize", place);
    return () => {
      watch.disconnect();
      window.removeEventListener("resize", place);
      document.documentElement.style.removeProperty("--scene-lift");
    };
  }, [ground]);
}
