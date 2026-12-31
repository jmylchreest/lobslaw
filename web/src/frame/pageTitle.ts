import { safeTitle } from "../lib/jobThreads";

/** The browser tab's title: what needs you, then the named hob or job, else the page. */
export function pageTitle(title: string | undefined, needsYou: number, name?: string) {
  const page = name ? safeTitle(name) : title;
  return `${needsYou > 0 ? `(${needsYou}) ` : ""}${page ? `${page} · ` : ""}Hob`;
}
