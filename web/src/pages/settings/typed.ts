import type { PrefPatch } from "../../hearth/prefQueue";

export type Typed = Pick<PrefPatch, "quietStart" | "quietEnd" | "timezone">;

export function quietProblem({ quietStart, quietEnd }: PrefPatch) {
  if (!quietStart && !quietEnd) return "";
  if (!quietStart) return "Not saved yet. Choose a start time too.";
  if (!quietEnd) return "Not saved yet. Choose an end time too.";
  return quietStart === quietEnd ? "Not saved yet. Start and end must be different." : "";
}

/** What is ready to save; quiet times go as a pair. */
export function finished(keys: readonly (keyof Typed)[], typed: Typed, saved: PrefPatch): Typed | undefined {
  const next = Object.fromEntries(keys.map(key => [key, (typed[key] ?? saved[key] ?? "").trim()])) as Typed;
  if (keys.includes("timezone")) return next.timezone ? next : undefined;
  return quietProblem(next) ? undefined : next;
}
