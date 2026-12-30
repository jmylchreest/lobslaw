import type { PrefPatch } from "../../hearth/prefQueue";

export type Typed = Pick<PrefPatch, "quietStart" | "quietEnd" | "timezone">;

export function quietProblem({ quietStart, quietEnd }: PrefPatch) {
  if (!quietStart && !quietEnd) return "";
  if (!quietStart) return "Not saved yet. Choose a start time too.";
  if (!quietEnd) return "Not saved yet. Choose an end time too.";
  return quietStart === quietEnd ? "Not saved yet. Start and end must be different." : "";
}

/** What was typed, once it is ready to save. Quiet times must fit together. */
export function finished(keys: readonly (keyof Typed)[], typed: Typed, saved: PrefPatch): Typed | undefined {
  const next = Object.fromEntries(keys.flatMap(key => typed[key] === undefined ? [] : [[key, typed[key].trim()]])) as Typed;
  if (keys.includes("timezone")) return next.timezone ? next : undefined;
  return quietProblem({ ...saved, ...next }) ? undefined : next;
}
