import { useSearchParams } from "react-router-dom";
import { AddHob } from "../../features/add-hob";
import { useDesk } from "../../frame/DeskProvider";
import { workshopCapacity } from "../../hearth/HobPortrait";
import { ScenePage } from "../../templates/scene-page";

const WORDS = ["no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"];
const word = (n: number) => WORDS[n] ?? String(n);
const Word = (n: number) => word(n)[0].toUpperCase() + word(n).slice(1);

function room(hobs: number) {
  if (hobs >= workshopCapacity) return `${Word(hobs)} live here now, which is all there is room for.`;
  if (!hobs) return `Nobody lives here yet. There is room for ${word(workshopCapacity)}.`;
  return `${Word(hobs)} ${hobs === 1 ? "lives" : "live"} here now, with room for ${word(workshopCapacity - hobs)} more.`;
}

export function AddHobPage() {
  const { team, bots, reloadTeam } = useDesk();
  const [params] = useSearchParams();
  return <ScenePage title="Who would you like?" intro={team && room(team.bots ?? 0)}>
    <AddHob key={team?.id} team={team} hobs={bots} asked={params.get("starter")} reload={reloadTeam} />
  </ScenePage>;
}
