import { matchRoutes, type Location } from "react-router-dom";
import { safeTitle } from "./jobThreads";

// The routes Hearth draws, so a path it does not know gets no page's name.
const pages = [
  { path: "/inbox/:id?", handle: "Inbox" },
  { path: "/board", handle: "Board" },
  { path: "/schedules", handle: "Schedules" },
  { path: "/schedules/new", handle: "Schedules" },
  { path: "/schedules/monitor", handle: "Schedules" },
  { path: "/artifacts/:id?", handle: "Files" },
  { path: "/shared/:id", handle: "Files" },
  { path: "/hobs/:id?", handle: "Team" },
  { path: "/bots/new", handle: "Add a hob" },
  { path: "/jobs/:id", handle: "Jobs" },
  { path: "/threads/:id?", handle: "Jobs" },
  { path: "/approvals/:id?", handle: "Approvals" },
  { path: "/learned", handle: "Learned" },
  { path: "/settings", handle: "Settings" },
  { path: "/settings/delivery", handle: "Settings" },
];

/** The browser tab's title: what needs you, then the named hob or job, else the page. */
export function pageTitle(location: Pick<Location, "pathname">, needsYou: number, name?: string) {
  const page = name ? safeTitle(name) : matchRoutes(pages, location)?.at(-1)?.route.handle;
  return `${needsYou > 0 ? `(${needsYou}) ` : ""}${page ? `${page} · ` : ""}Hob`;
}
