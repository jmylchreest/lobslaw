import { useChatSessions } from "../../components/ChatSessions";
import { ActivityCard } from "../../features/activity-card";
import { HobCard, HobCards } from "../../features/hob-card";
import { useDesk } from "../../frame/DeskProvider";
import { teamActivity, teamSummary } from "../../hearth/presentation";
import { usePhoneLayout } from "../../hearth/WorkspaceHeader";
import { byStatus, hobNow, hobsTitle } from "../../lib/hobNow";
import { useKeepingUp } from "../../lib/keepingUp";
import { known } from "../../lib/standing";
import { ScenePage } from "../../templates/scene-page";
import { ButtonLink } from "../../ui/button-link";

export function Hobs() {
  const desk = useDesk();
  const { bots, state, user, work, inbox, read } = desk;
  const sure = known(state, read);
  useKeepingUp(() => void desk.reloadTeam());
  const { sessions } = useChatSessions();
  const phone = usePhoneLayout();
  const people = bots.map(bot => hobNow(bot, desk, sessions)).sort(byStatus);
  const rows = teamActivity({ activity: work, deliveries: inbox.entries, waiting: inbox.waiting, approvals: inbox.otherApprovals, bots });
  // The roster has loaded once the account has.
  const title = phone || !user ? "Hobs" : hobsTitle(bots.length);
  // The cards show who is free, so only the busy are summed up.
  const busy = people.filter(p => p.status === "Needs you" || p.status === "Working");
  const intro = !phone && busy.length ? teamSummary(busy) : undefined;

  return <ScenePage title={title} intro={intro} note={sure.notes.join(" ") || undefined} high
    actions={!state.demo && <ButtonLink to="/bots/new" icon="plus" iconOnly={phone}>Add a hob</ButtonLink>}>
    <HobCards>{people.map(now => <HobCard key={now.bot.id} now={now} />)}</HobCards>
    <ActivityCard rows={rows} bots={bots} empty={sure.needsKnown && sure.runningKnown ? undefined : sure.checking ? "Checking…" : "Couldn’t check what has happened."} />
  </ScenePage>;
}
