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
import { hearthApi, type Snapshot } from "../../hearth/model";
import { hobRole } from "../../hearth/presentation";
import { usePhoneLayout } from "../../hearth/WorkspaceHeader";
import { changeHob, noteKey, removeHob, saveNote, useFreshHob, useWriting } from "../../lib/hobChanges";
import { hobNow } from "../../lib/hobNow";
import { inTime } from "../../lib/inTime";
import { useKeepingUp } from "../../lib/keepingUp";
import { known } from "../../lib/standing";
import { ScenePage } from "../../templates/scene-page";
import { ButtonLink } from "../../ui/button-link";
import { Toolbar } from "../../ui/toolbar";

export function Hob() {
  const { botId = "" } = useParams();
  const desk = useDesk();
  const { bots, state, user, team, read, reload, reloadTeam, showNote, check, setRoster, setMessage, newJob } = desk;
  const { sessions } = useChatSessions();
  const navigate = useNavigate();
  const phone = usePhoneLayout();
  const tools = useLoad(() => api.tools());
  const busy = useWriting(botId);
  const bot = bots.find(b => b.id === botId);
  const hob = useFreshHob(bot, { getBot: api.getBot, setRoster, lost: () => void reloadTeam(), back: () => void tools.reload() });
  useKeepingUp(() => { void reloadTeam(); void tools.reload(); });
  const allHobs = <ButtonLink to="/hobs" icon="back">All hobs</ButtonLink>;

  if (!bot) return <ScenePage title={user ? "No hob here" : "Hobs"} intro={user ? "They may have been deleted, or live in another workshop." : "Looking for them…"} actions={allHobs}>{null}</ScenePage>;

  const now = hobNow(bot, desk, sessions), { name } = now;
  const rest = (on: boolean) => void changeHob(bot, !on, { updateBot: api.updateBot, getBot: api.getBot, setRoster, setMessage, reload: reloadTeam },
    on ? { done: `${name} is resting`, refused: `${name} is still at work.` } : { done: `${name} is back at work`, refused: `${name} is still resting.` });
  const key = noteKey(user, bot.id), saved = state.notes?.[bot.id] || "";
  const save = () => void saveNote(key, name, saved, {
    read: () => hearthApi.get<Snapshot>("", inTime()).then(({ notes, revision, checksNotes }) => ({ note: notes?.[bot.id] || "", revision, checksNotes })),
    post: (text, from) => hearthApi.post<{ revision?: string }>("notes", { bot: bot.id, team: team?.id || "", text, from }, inTime()), show: (note, revision) => showNote(bot.id, note, revision), reload, setMessage,
  });

  return <ScenePage title={name} intro={hobRole(bot)} note={known(state, read).notes.join(" ") || undefined}
    actions={<Toolbar>{phone && allHobs}<ButtonLink to={`/schedules/monitor?bot=${encodeURIComponent(bot.id)}`}>Watch for a change</ButtonLink></Toolbar>}>
    <HobProfile key={bot.id}
      about={<AboutHob now={now} busy={busy} talk={phone} onGive={() => newJob({ bot: bot.id })}
        onRest={rest} />}
      tools={<HobTools key={bot.id} bot={hob.fresh ? bot : undefined} name={name} catalogue={tools.data ?? undefined} error={hob.error ?? tools.error?.message}
        onRetry={() => { hob.retry(); void tools.reload(); }} sample={state.demo && !!tools.error} change={state.demo ? undefined : `/bots/${encodeURIComponent(bot.id)}?settings`} />}>
      <HobNotes name={name} draftKey={key} saved={saved} onSave={save} />
      <WorkHistory jobs={(state.jobs || []).filter(job => job.bot === bot.id)} />
      <DeleteHob name={name} leads={team?.coordinator_bot_id === bot.id ? team.name : undefined} loadImpact={() => api.botDeleteImpact(bot.id)}
        onDelete={() => void removeHob(bot, { deleteBot: api.deleteBot, listBots: api.listBots, setRoster, reload: check, leave: () => navigate("/hobs"), setMessage })} />
    </HobProfile>
  </ScenePage>;
}
