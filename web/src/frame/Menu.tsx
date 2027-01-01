import { useId, useLayoutEffect, useRef } from "react";
import { Link } from "react-router-dom";
import { Icon } from "../ui/icon";
import { MoreTab } from "./MoreSheet";
import { fileGroups } from "../lib/presentation";
import { useFrameDesk } from "./DeskProvider";
import { currentMark, headerTabs, litPath, morePages, phoneTabs, type Page } from "./page";

/** Tabs in the header, or the bar at the bottom on phones. */
export function Menu({ pages, page, phone, onSearch }: { pages: readonly Page[]; page?: Page; phone: boolean; onSearch: () => void }) {
  const { inbox: summary, state, userName, team, groups, setGroup, coordinator } = useFrameDesk();
  // Counted as Files counts them.
  const unreadFiles = state ? fileGroups(state, team?.id, { show: "all", search: "", format: "", bot: "", sort: "newest" }).unread : 0;
  const navIds = useId();
  const bar = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const element = bar.current, { style } = document.documentElement;
    if (!phone || !element) return;
    const sizes = new ResizeObserver(() => style.setProperty("--hb-phone-bar", `${element.offsetHeight}px`));
    sizes.observe(element);
    return () => { sizes.disconnect(); style.removeProperty("--hb-phone-bar"); };
  }, [phone]);
  const sections = phone ? phoneTabs(pages) : headerTabs(pages);
  // On phones a hob's chat lights Ask rather than Home.
  const chatting = phone && page?.layout === "chat";
  const tabs = sections.map(({ path: to, menu: { icon, label } }, index) => {
    // Screen readers hear the counts after the name.
    const needs = to === "/" ? summary.needsYou : 0;
    const unread = to === "/artifacts" ? unreadFiles : 0;
    const id = `${navIds}-${index}`;
    const meta = [needs > 0 && `${id}-needs`, unread > 0 && `${id}-unread`].filter(Boolean).join(" ");
    const content = <>
      <Icon name={icon} size={phone ? 22 : 16} />
      <span id={meta ? `${id}-name` : undefined}>{label}</span>
      {needs > 0 && <span className="hb-tab-count attention" id={`${id}-needs`}>{needs}<span className="sr-only"> {needs === 1 ? "needs" : "need"} you</span></span>}
      {unread > 0 && <span className="hb-tab-count" id={`${id}-unread`}>{unread}<span className="sr-only"> unread</span></span>}
    </>;
    const naming = { "aria-labelledby": meta ? `${id}-name` : undefined, "aria-describedby": meta || undefined };
    const lit = !chatting && litPath(page) === to;
    return <Link key={to} to={to} className={lit ? "active" : ""} aria-current={chatting ? undefined : currentMark(page, to)} {...naming}>{content}</Link>;
  });
  if (phone) {
    // With no hob yet, Ask leads to adding one.
    const ask = <Link key="ask" to={coordinator ? `/bots/${encodeURIComponent(coordinator.id)}` : "/hobs"} className={`hb-tab-ask${chatting ? " active" : ""}`}
      aria-label={coordinator ? `Ask ${coordinator.display_name || coordinator.id}` : "Add a hob to ask"} aria-current={chatting ? "page" : undefined}><Icon name="chat" size={26} /></Link>;
    tabs.splice(Math.ceil(tabs.length / 2), 0, ask);
  }
  return (
    <nav ref={bar} className={phone ? "hb-tabbar" : "hb-tabs"} aria-label="Sections">
      {tabs}
      {phone && <MoreTab waiting={summary.requests.length} name={userName} demo={!!state?.demo} places={morePages(pages)} page={page} onSearch={onSearch} groups={groups} team={team} onGroupChange={setGroup} />}
    </nav>
  );
}
