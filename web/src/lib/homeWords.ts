const NUMBERS = ["no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine"];
const counted = (n: number, one: string, many: string) => `${NUMBERS[n] ?? n} ${n === 1 ? one : many}`;
const sentence = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

export interface HomeFacts {
  /** Requests and questions waiting on the reader. */
  needs: number;
  running: number;
  /** Scheduled runs still to come today. */
  due: number;
  /** The reader's local hour, 0 to 23. */
  hour: number;
  /** The first full check has not answered yet. */
  checking?: boolean;
  /** A source failed or was cut short. */
  partial?: boolean;
}

/** Home's headline and the line under it. Neither claims more than was loaded. */
export function homeWords({ needs, running, due, hour, checking, partial }: HomeFacts) {
  const evening = hour >= 17 || hour < 5;
  const work = running ? `${counted(running, "job", "jobs")} still running` : "";
  if (needs) {
    const title = evening && needs <= 2 ? "Nearly done for today." : `${sentence(counted(needs, "thing needs", "things need"))} you.`;
    return { title, intro: `${sentence(counted(needs, "request", "requests"))}, ${work || "nothing else running"}.` };
  }
  if (checking) return { title: "Checking the house.", intro: "Looking for anything that needs you." };
  if (partial) return { title: "Not everything loaded.", intro: `Nothing needs you in what did load.${work ? ` ${sentence(work)}.` : ""}` };
  const intro = `Nobody needs you. ${work ? sentence(work) : "Nothing is running"}.`;
  if (running) return { title: evening ? "Nothing needs you tonight." : "Work is under way.", intro };
  if (due) return { title: "All quiet for now.", intro };
  return { title: evening ? "All done for today." : "All clear.", intro };
}
