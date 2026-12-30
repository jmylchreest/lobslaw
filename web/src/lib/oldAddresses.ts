/** Where an old Inbox list address lands now, keeping any other query values. */
export function inboxAddress(search: string) {
  const query = new URLSearchParams(search);
  const filter = query.get("filter");
  query.delete("filter");
  if (filter !== "needs") query.set("show", filter === "archived" ? "archived" : "unread");
  const rest = query.toString();
  return `${filter === "needs" ? "/" : "/artifacts"}${rest ? `?${rest}` : ""}`;
}

const chatQueries = ["report", "work", "brief"];

/** The main chat lived at "/", so an old link with a chat query goes to the lead. */
export const isOldChatLink = (search: string) => {
  const query = new URLSearchParams(search);
  return chatQueries.some(name => query.has(name));
};
