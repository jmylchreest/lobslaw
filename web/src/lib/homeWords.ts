const NUMBERS = ["no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine"];
const counted = (n: number, one: string, many: string) => `${NUMBERS[n] ?? n} ${n === 1 ? one : many}`;
const sentence = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

export interface HomeFacts {
  /** Requests and questions waiting on the reader. */
  needs: number;
  /** How many of those are a hob's questions. */
  questions?: number;
  running: number;
  /** Events and runs still to come today. */
  due: number;
  /** The hour in the workspace's time zone, 0 to 23. */
  hour: number;
  /** Everything that could need the reader has been read. */
  needsKnown: boolean;
  /** The hobs loaded, so their requests can be told apart. */
  hobsKnown?: boolean;
  /** Everything that could be running has been read. */
  runningKnown: boolean;
  /** Today's diary has been read. */
  dayKnown: boolean;
  /** A first read has not answered yet. */
  checking?: boolean;
}

/** Home's headline and the line under it. Neither claims more than is known. */
export function homeWords({ needs, questions = 0, running, due, hour, needsKnown, hobsKnown = true, runningKnown, dayKnown, checking }: HomeFacts) {
  const evening = hour >= 17 || hour < 5;
  const work = running ? `${counted(running, "job", "jobs")} still running` : "";
  if (needs) {
    const title = evening && needs <= 2 && needsKnown && dayKnown ? "Nearly done for today." : `${sentence(counted(needs, "thing needs", "things need"))} you.`;
    const waiting = [
      needs > questions && counted(needs - questions, "request", "requests"),
      questions && counted(questions, "question", "questions"),
    ].filter(Boolean).join(", ");
    const rest = work || (runningKnown ? "nothing else running" : "");
    return { title, intro: `${sentence(waiting)}${rest && `, ${rest}`}.${needsKnown ? "" : " There may be more."}` };
  }
  if (checking) return { title: "Checking the house.", intro: "Looking for anything that needs you." };
  if (!needsKnown) return { title: "Not everything loaded.", intro: `${hobsKnown ? "Nothing needs you in what did load." : "Couldn’t check what needs you."}${work && ` ${sentence(work)}.`}` };
  if (!runningKnown) return { title: "Nobody needs you.", intro: work ? `${sentence(work)}.` : "Couldn’t check what is running." };
  const intro = `Nobody needs you. ${work ? sentence(work) : "Nothing is running"}.`;
  if (running) return { title: evening && dayKnown ? "Nothing needs you tonight." : "Work is under way.", intro };
  if (!dayKnown) return { title: "Nobody needs you.", intro: "Nothing is running. The calendar hasn’t been read." };
  if (due) return { title: "All quiet for now.", intro };
  return { title: evening ? "All done for today." : "All clear.", intro };
}
