import type { LearnedReview } from "../../api";

/** Console's own words for where a proposal came from. */
export function provenance({ origin, pending }: Pick<LearnedReview, "origin" | "pending">, hob: string | undefined) {
  const who = hob ?? "A hob", theirs = hob ? `${hob}’s idea` : "The idea";
  // Nothing records who proposed a change.
  if (pending) return { title: hob ? `A change for ${hob}` : "A change to look over", line: "This changes something already learned.", side: "The change", kind: "Change" };
  switch (origin) {
    case "review": return { title: hob ? `${hob} has an idea` : "An idea to look over", line: `${who} suggested this after looking back over its work.`, side: theirs, kind: `New, by ${who}` };
    case "job": return { title: "An idea you saved", line: "You saved this from a job.", side: "What you saved", kind: "New, by you" };
    default: return { title: hob ? `An idea for ${hob}` : "An idea to look over", line: "Hob doesn’t know where this came from.", side: "The idea", kind: "New" };
  }
}

export const currentTitle = (review: LearnedReview) => review.active ? "Now" : "Current version, not in use";
