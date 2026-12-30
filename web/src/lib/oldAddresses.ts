/** Where an old Inbox list address lands now, keeping any other query values. */
export function inboxAddress(search: string) {
  const query = new URLSearchParams(search);
  const filter = query.get("filter");
  query.delete("filter");
  if (filter !== "needs") query.set("show", filter === "archived" ? "archived" : "unread");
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

const chatQueries = ["report", "work", "brief"];

/** The main chat lived at "/", so an old link with a chat query goes to the lead. */
export const isOldChatLink = (search: string) => {
  const query = new URLSearchParams(search);
  return chatQueries.some(name => query.has(name));
};
