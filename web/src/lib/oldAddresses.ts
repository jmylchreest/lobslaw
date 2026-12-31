const chatQueries = ["report", "work", "brief"];

/** Where an old Inbox list address lands now, keeping any other query values. */
export function inboxAddress(search: string) {
  const query = new URLSearchParams(search);
  const filter = query.get("filter");
  query.delete("filter");
  // With these, Home would take it for an old chat link.
  if (filter === "needs") for (const name of [...chatQueries, "version"]) query.delete(name);
  if (filter === "unread" || filter === "archived") query.set("show", filter);
  const rest = query.toString();
  return `${filter === "needs" ? "/" : "/artifacts"}${rest ? `?${rest}` : ""}`;
}

/** Where the old Board and All jobs land. The Board's open job becomes its own page. */
export function jobsAddress(path: string, search: string) {
  const query = new URLSearchParams(search);
  const job = query.get("job");
  query.delete("job");
  // All jobs listed every job, so it opens on all time.
  if (!job && path.startsWith("/threads")) query.set("time", "all");
  const rest = query.toString();
  return `${job ? `/threads/${encodeURIComponent(job)}` : "/jobs"}${rest ? `?${rest}` : ""}`;
}

/** The main chat lived at "/", so an old link with a chat query goes to the lead. */
export const isOldChatLink = (search: string) => {
  const query = new URLSearchParams(search);
  return chatQueries.some(name => query.has(name));
};
