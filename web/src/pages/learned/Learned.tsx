import { LearnedIdeas, useLearnedQueue } from "../../features/learned-idea";
import { useDesk } from "../../frame/DeskProvider";
import { botName } from "../../hearth/presentation";
import { ScenePage } from "../../templates/scene-page";
import { oneLine } from "../../ui/code-block";

// Longer summaries are read in the card, not on the sky.
const SHORT = 160;

export function Learned() {
  const { bots } = useDesk();
  const queue = useLearnedQueue();
  const { current } = queue;
  const hob = current?.author?.startsWith("bot:") ? oneLine(botName(bots, current.author.slice(4))) : undefined;
  const summary = current && oneLine(current.pending?.description || current.description || "");

  return <ScenePage
    title={hob ? `${hob} has an idea` : current ? "An idea to look over" : queue.loading || queue.error ? "Something learned" : "No ideas waiting"}
    intro={!current ? undefined : summary && summary.length <= SHORT ? summary : "Nothing changes until you choose."}>
    <LearnedIdeas queue={queue} idea={hob ? `${hob}’s idea` : "The idea"} />
  </ScenePage>;
}
