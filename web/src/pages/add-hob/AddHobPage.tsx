import { useSearchParams } from "react-router-dom";
import { AddHob } from "../../features/add-hob";
import { useDesk } from "../../frame/DeskProvider";
import { workshopCapacity } from "../../features/hob-portrait";
import { NumberWord, numberWord } from "../../lib/words";
import { ScenePage } from "../../templates/scene-page";
import { Button } from "../../ui/button";
import { Card } from "../../ui/card";
import { KeepFocus } from "../../ui/keep-focus";
import { Surface } from "../../ui/surface";

function room(hobs: number) {
  if (hobs >= workshopCapacity) return `${NumberWord(hobs)} live here now, which is all there is room for.`;
  if (!hobs) return `Nobody lives here yet. There is room for ${numberWord(workshopCapacity)}.`;
  return `${NumberWord(hobs)} ${hobs === 1 ? "lives" : "live"} here now, with room for ${numberWord(workshopCapacity - hobs)} more.`;
}

export function AddHobPage() {
  const { team, bots, read, reloadTeam, setRoster, setMessage, keptAdd } = useDesk();
  const [params] = useSearchParams();
  return <ScenePage title="Who would you like?" intro={team && room(team.bots ?? 0)}>
    {team || read.hobs
      ? <AddHob key={team?.id} team={team} hobs={bots} asked={params.get("starter")} reload={reloadTeam} say={setMessage}
        kept={keptAdd(team?.id ?? "")} arrive={bot => setRoster(list => [...list.filter(other => other.id !== bot.id), bot])} />
      : read.hobs === undefined ? <Surface><p role="status">Checking who lives here…</p></Surface>
      : <KeepFocus><Card title="Couldn’t read your workshop" foot={<Button onClick={() => void reloadTeam()}>Try again</Button>}>
        <p>We need to know who lives here before anyone can join.</p>
      </Card></KeepFocus>}
  </ScenePage>;
}
