import { Link } from "react-router-dom";
import { useDesk } from "../../frame/DeskProvider";
import { botName } from "../../hearth/presentation";
import { ButtonLink } from "../../ui/button-link";
import { KeepFocus } from "../../ui/keep-focus";
import { Section } from "../../ui/section";
import { SettingRow } from "../../ui/setting-row";

export function LatestDeliveries() {
  const { state, team, bots } = useDesk();
  const latest = (state.deliveries || []).filter(d => !d.archived && (!team || d.team === team.id)).slice(0, 2);
  return <Section title="Latest deliveries">
    <KeepFocus>{latest.map(d => <SettingRow key={d.id} label={<Link to={`/inbox/${encodeURIComponent(d.id)}`}>{d.title}</Link>}
      hint={`${botName(bots, d.bot)} · ${d.kind === "result" ? "Report" : "Update"}`} />)}</KeepFocus>
    {!latest.length && <p>New work will appear in the Inbox when a hob delivers it.</p>}
    <p><ButtonLink to="/inbox" icon="arrow">Open your Inbox</ButtonLink></p>
  </Section>;
}
