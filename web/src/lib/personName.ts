/** Prefer names already visible to the reader; otherwise show the principal's tidied id. */
export function personName(name: string | undefined, user = "", displayName = "", bots: readonly { id: string; display_name: string }[] = []) {
  if (user && name?.replace(/^user:/, "") === user.replace(/^user:/, "") && displayName) return displayName;
  if (name?.startsWith("bot:")) {
    const hob = bots.find(bot => bot.id === name.slice(4));
    if (hob?.display_name) return hob.display_name;
  }
  return (name || "").replace(/^(?:user|bot):/, "").replace(/^./, c => c.toUpperCase());
}
