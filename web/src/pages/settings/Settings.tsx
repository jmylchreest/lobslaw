import { GitHubPanel } from "../../features/github-connection";
import { useDesk } from "../../frame/DeskProvider";
import { PanelPage } from "../../templates/panel-page";
import { Columns } from "../../ui/columns";
import { Section } from "../../ui/section";
import { Toggle } from "../../ui/toggle";
import { AccountAndDevice } from "./AccountAndDevice";
import { LatestDeliveries } from "./LatestDeliveries";
import { Limits } from "./Limits";
import { ReachingYou } from "./ReachingYou";
import { ViewOutside } from "./ViewOutside";

export function Settings() {
  const { state, user, debug, setDebug, showDailyBrief, setShowDailyBrief } = useDesk();
  return <PanelPage title="Settings">
    <Columns>
      <ViewOutside />
      <ReachingYou />
      <Limits />
      <GitHubPanel key={user} demo={state.demo} />
      <Section title="In chat">
        <Toggle label="Show the Today panel" hint="Keep what needs you, today’s deliveries, calendar and coming-up runs beside the main chat."
          checked={showDailyBrief} onChange={setShowDailyBrief} />
        <Toggle label="Show tool activity in chat" hint="See the steps your helpers take as they work." checked={debug} onChange={setDebug} />
      </Section>
      <AccountAndDevice />
      <LatestDeliveries />
    </Columns>
  </PanelPage>;
}
