import { matchRoutes, type Location } from "react-router-dom";
import { safeTitle } from "./jobThreads";

const pages = [
  { path: "/inbox/*", handle: "Inbox" },
  { path: "/board", handle: "Board" },
  { path: "/schedules/*", handle: "Schedules" },
  { path: "/artifacts/*", handle: "Files" },
  { path: "/shared/*", handle: "Files" },
  { path: "/hobs/*", handle: "Team" },
  { path: "/bots/new", handle: "Add a hob" },
  { path: "/jobs/*", handle: "Jobs" },
  { path: "/threads/*", handle: "Jobs" },
  { path: "/approvals/*", handle: "Approvals" },
  { path: "/learned", handle: "Learned" },
  { path: "/settings/*", handle: "Settings" },
];

/** The browser tab's title: what needs you, then the named hob or job, else the page. */
export function pageTitle(location: Pick<Location, "pathname">, needsYou: number, name?: string) {
  const page = name ? safeTitle(name) : matchRoutes(pages, location)?.at(-1)?.route.handle;
  return `${needsYou > 0 ? `(${needsYou}) ` : ""}${page ? `${page} · ` : ""}Hob`;
}
