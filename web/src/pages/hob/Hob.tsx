import { useNavigate, useParams } from "react-router-dom";
import { api } from "../../api";
import { useChatSessions } from "../../components/ChatSessions";
import { useLoad } from "../../components/ui";
import { DeleteHob } from "../../features/delete-hob";
import { HobNotes } from "../../features/hob-notes";
import { AboutHob, HobProfile } from "../../features/hob-profile";
import { HobTools } from "../../features/hob-tools";
import { WorkHistory } from "../../features/work-history";
import { useDesk } from "../../frame/DeskProvider";
import { hobRole } from "../../hearth/presentation";
import { usePhoneLayout } from "../../hearth/WorkspaceHeader";
import { changeHob, removeHob, useWriting } from "../../lib/hobChanges";
import { hobNow } from "../../lib/hobNow";
import { ScenePage } from "../../templates/scene-page";
import { ButtonLink } from "../../ui/button-link";
import { Toolbar } from "../../ui/toolbar";

export function Hob() {
  const { botId = "" } = useParams();
  const desk = useDesk();
  const { bots, state, user, team, mutate, reload, setRoster, setMessage, newJob } = desk;
  const { sessions } = useChatSessions();
  const navigate = useNavigate();
  const phone = usePhoneLayout();
  const tools = useLoad(() => api.tools());
  const busy = useWriting(botId);
  const bot = bots.find(b => b.id === botId);
  const allHobs = <ButtonLink to="/hobs" icon="back">All hobs</ButtonLink>;

  if (!bot) return <ScenePage title={user ? "No hob here" : "Hobs"} intro={user ? "They may have been deleted, or live in another workshop." : "Looking for them…"} actions={allHobs}>{null}</ScenePage>;

  const now = hobNow(bot, desk, sessions), { name } = now;
  const change = (patch: Parameters<typeof changeHob>[1], done: string, refused: string) =>
    void changeHob(bot, patch, { updateBot: api.updateBot, setRoster, setMessage }, { done, refused });

  return <ScenePage title={name} intro={hobRole(bot)}
    actions={<Toolbar>{phone && allHobs}<ButtonLink to={`/schedules/monitor?bot=${encodeURIComponent(bot.id)}`}>Add a monitor</ButtonLink></Toolbar>}>
    <HobProfile key={bot.id}
      about={<AboutHob now={now} busy={busy} talk={phone} onGive={() => newJob({ bot: bot.id })}
        onRest={rest => change({ enabled: !rest }, rest ? `${name} is resting` : `${name} is back at work`, rest ? `${name} is still at work.` : `${name} is still resting.`)} />}
      tools={<HobTools bot={bot} name={name} catalogue={tools.data ?? undefined} error={tools.error?.message} onRetry={() => void tools.reload()}
        onSave={(list, label, on) => change({ tools: list }, `${label} is ${on ? "on" : "off"} for ${name}`, `${label} did not change.`)} onRefuse={setMessage} />}>
      <HobNotes name={name} saved={state.notes?.[bot.id] || ""} onSave={text => mutate("notes", { bot: bot.id, team: team?.id || "", text })
        .then(() => setMessage(`Notes for ${name} saved`), error => setMessage(`Notes for ${name} were not saved. ${error.message}`))} />
      <WorkHistory jobs={(state.jobs || []).filter(job => job.bot === bot.id)} />
      <DeleteHob name={name} leads={team?.coordinator_bot_id === bot.id ? team.name : undefined} loadImpact={() => api.botDeleteImpact(bot.id)}
        onDelete={() => void removeHob(bot, { deleteBot: api.deleteBot, setRoster, reload, leave: () => navigate("/hobs"), setMessage })} />
    </HobProfile>
  </ScenePage>;
}
