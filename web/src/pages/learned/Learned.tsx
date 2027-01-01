import { personName } from "../../lib/personName";
import { LearnedIdeas, provenance, useLearnedQueue } from "../../features/learned-idea";
import { useDesk } from "../../frame/DeskProvider";
import { botName } from "../../lib/presentation";
import { oneLine } from "../../lib/hiddenText";
import { ScenePage } from "../../templates/scene-page";

export function Learned() {
  const { bots, setMessage, keptLearned, user, userName } = useDesk();
  const queue = useLearnedQueue(keptLearned, setMessage);
  const { shown } = queue;
  const hobOf = (author?: string) => author?.startsWith("bot:") ? oneLine(botName(bots, author.slice(4))) : undefined;

  return <ScenePage
    title={shown ? provenance(shown, hobOf(shown.author)).title : queue.error ? "Something learned" : queue.loading ? "Learned" : "No ideas waiting"}
    intro={shown && "Nothing changes until you choose."}>
    <LearnedIdeas queue={queue} hobOf={hobOf} personOf={id => personName(id, user, userName, bots)} />
  </ScenePage>;
}
