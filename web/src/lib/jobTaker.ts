import type { Bot, Group } from "../api";
import type { JobInput, Snapshot } from "./model";

/** Who takes a job: the chosen hob or the lead, with that hob's workshop and standing notes. */
export function jobTaker(bots: Bot[], bot: string, team: Group | undefined, notes: Snapshot["notes"]): Pick<JobInput, "bot" | "team" | "context"> {
  const hobs = bots.filter(b => b.enabled);
  const choice = bot || (hobs.find(b => b.is_coordinator) || hobs[0])?.id || "";
  return { bot: choice, team: team?.id || bots.find(b => b.id === choice)?.group_id || "", context: notes?.[choice] || "" };
}
