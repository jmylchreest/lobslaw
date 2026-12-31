import type { Bot, ToolInfo } from "../api";
import { toolDisplayName } from "../toolNames";

// These mirror what the server does with a hob's list.
const githubWrite = (name: string) => /^github_(comment|review|merge|create_branch|commit|open_pull_request)$/.test(name);
const leadOnly = (name: string) => /^(memory|pinned|dream|session)_/.test(name);
const FIRST = ["web_search", "fetch_url", "read_file", "post_hob_delivery"];
const rank = (name: string) => { const at = FIRST.indexOf(name); return at < 0 ? FIRST.length : at; };
const guide = (tool: ToolInfo) => tool.kind === "prose_skill";

type Hob = Pick<Bot, "tools" | "is_coordinator">;
const usable = (bot: Hob) => (name: string) => bot.is_coordinator || !leadOnly(name);
/** The names on a hob's list, as the server matches them. */
const named = (bot: Hob) => [...new Set((bot.tools ?? []).map(name => name.trim()).filter(Boolean))].filter(usable(bot));

export interface HobUses {
  /** An empty list, which allows everything but its own GitHub writes. */
  every: boolean;
  tools: { name: string; label: string; hint?: string }[];
  /** Named, but not in the node's list just now. */
  unlisted: string[];
  /** Guides a hob cannot read without Skill view. */
  unread: string[];
}

/** What a hob may use now, by the server's own rules. */
export function hobUses(bot: Hob, catalogue: readonly ToolInfo[]): HobUses {
  const every = !bot.tools?.length, chosen = named(bot);
  const allowed = catalogue.filter(tool => usable(bot)(tool.name) && (every ? !githubWrite(tool.name) : chosen.includes(tool.name)))
    .sort((a, b) => rank(a.name) - rank(b.name));
  return {
    every,
    tools: allowed.map(tool => ({ name: tool.name, label: guide(tool) ? tool.name : toolDisplayName(tool.name), hint: tool.description })),
    unlisted: chosen.filter(name => !catalogue.some(tool => tool.name === name)),
    unread: every || chosen.includes("skill_view") ? [] : allowed.filter(guide).map(tool => tool.name),
  };
}

/** What an empty list allows, by the server's rules. */
export const everyTool = (bot: Pick<Bot, "is_coordinator">) => `every tool this node has, except its own GitHub write tools${bot.is_coordinator ? "" : ", and tools kept for the lead"}`;

/** A line on what a hob can use. */
export function toolsSummary(bot: Hob) {
  if (!bot.tools?.length) return `Can use ${everyTool(bot)}.`;
  const chosen = named(bot);
  if (!chosen.length) return "Can use no tools.";
  const names = chosen.slice(0, 3).map(toolDisplayName), rest = chosen.length - names.length;
  return `Can use: ${names.join(", ")}${rest ? ` and ${rest} more` : ""}.`;
}
