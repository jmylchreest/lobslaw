import type { Bot, ToolInfo } from "../api";
import { toolDisplayName } from "../toolNames";

// These mirror what the server does with a hob's list.
const githubWrite = (name: string) => /^github_(comment|review|merge|create_branch|commit|open_pull_request)$/.test(name);
const leadOnly = (name: string) => /^(memory|pinned|dream|session)_/.test(name);
const FIRST = ["web_search", "fetch_url", "read_file", "post_hob_delivery"];
const rank = (name: string) => { const at = FIRST.indexOf(name); return at < 0 ? FIRST.length : at; };
const label = (tool: ToolInfo) => tool.kind === "prose_skill" ? tool.name : toolDisplayName(tool.name);

export interface ToolRow { name: string; label: string; hint?: string; on: boolean }

/** An empty list means every usual tool, but no GitHub writes. */
export function toolRows(bot: Pick<Bot, "tools" | "is_coordinator">, catalogue: readonly ToolInfo[]): ToolRow[] {
  const chosen = bot.tools ?? [], all = !chosen.length;
  const rows = catalogue.filter(tool => bot.is_coordinator || !leadOnly(tool.name))
    .map(tool => ({ name: tool.name, label: label(tool), hint: tool.description, on: all ? !githubWrite(tool.name) : chosen.includes(tool.name) }))
    .sort((a, b) => rank(a.name) - rank(b.name));
  const missing = chosen.filter(name => !catalogue.some(tool => tool.name === name))
    .map(name => ({ name, label: toolDisplayName(name), hint: "Not installed here. It stays on the list until you turn it off.", on: true }));
  return [...rows, ...missing];
}

/** The list to save, or nothing where it would empty and so allow everything. */
export function toolsWith(bot: Pick<Bot, "tools">, catalogue: readonly ToolInfo[], name: string, on: boolean): string[] | undefined {
  const base = bot.tools?.length ? bot.tools : catalogue.map(tool => tool.name).filter(tool => !githubWrite(tool));
  const next = on ? [...new Set([...base, name])] : base.filter(tool => tool !== name);
  return next.length ? next : undefined;
}

/** A guide can only be read with skill_view. */
export const guideBlocked = (rows: readonly ToolRow[], catalogue: readonly ToolInfo[]) =>
  !rows.some(row => row.name === "skill_view" && row.on) && rows.some(row => row.on && catalogue.some(tool => tool.name === row.name && tool.kind === "prose_skill"));

/** A line on what a hob can use. */
export function toolsSummary(bot: Pick<Bot, "tools">) {
  const chosen = bot.tools ?? [];
  if (!chosen.length) return "Can use the usual tools.";
  const names = chosen.slice(0, 3).map(toolDisplayName), rest = chosen.length - names.length;
  return `Can use: ${names.join(", ")}${rest ? ` and ${rest} more` : ""}.`;
}
