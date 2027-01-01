import { useEffect, useState } from "react";
import { DecisionNotices } from "../features/decision-notices";
import { Link, Route, Routes, useLocation, useMatch } from "react-router-dom";
import { safeTitle } from "../lib/jobThreads";
import { MascotPortrait } from "../components/Mascot";
import { RequestActionsProvider } from "../features/request-actions";
import { CommandBar } from "./CommandBar";
import { isCommandShortcut } from "./commandItems";
import { PortraitFaces, PortraitSlots, renderHearthPortrait, workshopFaces, workshopPortraits } from "../features/hob-portrait";
import { Icon } from "../ui/icon";
import { pageTitle } from "./pageTitle";
import { NeedsYouBanner, PhoneChips } from "./PhoneBar";
import { botName, clock } from "../lib/presentation";
import { usePhoneLayout, WorkspaceHeader } from "./WorkspaceHeader";
import { AccountMenu, HomeWordmark, WorkspaceIdentity } from "./WorkspaceIdentity";
import { moveFocus, pageHeading } from "../lib/focus";
import { Button } from "../ui/button";
import { Beside } from "./beside";
import { useFrameDesk } from "./DeskProvider";
import { Opening, Unreachable } from "./gates";
import { HobList } from "./HobList";
import { Menu } from "./Menu";
import { matchPage, type Page } from "./page";
import { Stage } from "./Stage";
import { useChatBeside } from "./useChatBeside";
import { useLanding } from "./useLanding";
import { useSettled } from "./useSettled";

const applePlatform = () => typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform);

export function AppFrame({ pages }: { pages: readonly Page[] }) {
  const { state, error, retry, message, setMessage, groups, team, setGroup, userName, bots, coordinator, inbox: summary, approvals: teamApprovals, work, threads, mutate, newJob, setTopActions, prefSaving, read } = useFrameDesk();
  // Schedules has its own pause note.
  const onSchedules = !!useMatch({ path: "/schedules", end: true });
  const [commandOpen, setCommandOpen] = useState(false);
  const settled = useSettled(!!state, read.hobs !== undefined && read.approvals !== undefined);
  const location = useLocation();
  useLanding(location);
  const match = matchPage(pages, location);
  const page = match?.page;
  const searchable = !page?.bare;
  useEffect(() => {
    if (!searchable) return;
    const open = (event: KeyboardEvent) => {
      if (!isCommandShortcut(event)) return;
      event.preventDefault();
      setCommandOpen(true);
    };
    document.addEventListener("keydown", open);
    return () => document.removeEventListener("keydown", open);
  }, [searchable]);
  const { botId, jobId, threadId } = match?.params ?? {};
  const chat = page?.layout === "chat";
  const chatBot = chat ? botId : undefined;
  const wide = !page?.layout;
  const mobileDetail = !!page?.detail;
  const job = jobId ?? threadId;
  // Alerts can open another workshop's job, which threads leave out.
  const place = job ? threads.find(t => t.id === job)?.title ?? safeTitle(state?.jobs?.find(j => j.id === job)?.title ?? "") : botId && botName(bots, botId);
  const title = pageTitle(page?.title, summary.needsYou, place);
  const phone = usePhoneLayout();
  const aside = useChatBeside(page, match?.params ?? {});
  const sectionNav = <Menu pages={pages} phone={phone} page={page} onSearch={() => setCommandOpen(true)} />;

  const routes = <Routes>{pages.map(page => <Route key={page.path} path={page.path} element={page.element} />)}</Routes>;
  if (!state || !settled) return <Stage><title>{title}</title>{!state && error ? <Unreachable detail={error} onRetry={retry} /> : <Opening />}</Stage>;
  if (page?.bare) return <Stage><title>{title}</title>{routes}</Stage>;

  return (
    <PortraitSlots value={workshopPortraits(bots)}><PortraitFaces value={workshopFaces(bots, coordinator?.id)}>
      <title>{title}</title>
      <Stage className={`${mobileDetail ? "hb-focused " : ""}${chat ? "hb-chat-workspace" : ""}`.trim()}>
        <a className="hb-skip" href="#hearth-main">Skip to content</a>
        {phone ? <WorkspaceHeader groups={groups} team={team} onGroupChange={setGroup} actionsRef={setTopActions}>
          <PhoneChips bots={bots} coordinator={coordinator} state={state} approvals={teamApprovals} work={work} inbox={summary} threads={threads}
            currentBot={chatBot} />
        </WorkspaceHeader> : (
          <header className={`hb-header${aside.button ? " with-chat" : ""}`}>
            {aside.button}
            <div className="hb-brand">
              <HomeWordmark />
              <WorkspaceIdentity groups={groups} team={team} onGroupChange={setGroup}/>
            </div>
            {sectionNav}
            <div className="hb-header-end">
              <button type="button" className="hb-search" aria-haspopup="dialog" aria-keyshortcuts="Meta+K Control+K" title={`Jump to job, hob or file (${applePlatform() ? "⌘K" : "Ctrl K"})`} onClick={() => setCommandOpen(true)}>
                <Icon name="search" size={14}/><span>Jump to job, hob or file</span><kbd aria-hidden="true">{applePlatform() ? "⌘K" : "Ctrl K"}</kbd>
              </button>
              <AccountMenu name={userName} demo={state.demo} groups={groups} team={team} onGroupChange={setGroup} settled={prefSaving.settled}/>
            </div>
          </header>
        )}
        <MascotPortrait value={renderHearthPortrait}>
        <Beside value={aside.beside}>
        <RequestActionsProvider decideSample={(job, action) => mutate(`jobs/${encodeURIComponent(job)}`, { action })} announce={setMessage} quietSample={state.demo && !state.chatStarted}
          threadPath={id => id === aside.shown ? location.pathname : `/bots/${encodeURIComponent(id)}`}>
        <div className={`hb-layout${aside.panel ? " with-chat" : wide ? " wide" : ""}`}>
          {!phone && !wide && <HobList current={chatBot} onSchedules={onSchedules} />}
          {aside.panel}
          <main id="hearth-main" tabIndex={-1}>
            {error && <div className="hb-notice" role="alert"><strong>Can’t reach Hob just now.</strong> This is how things were at {clock(state.now || Date.now())}. {error} <Button onClick={retry}>Try now</Button></div>}
            {/* Only phones show this. Elsewhere it is under the hob list. */}
            {state.prefs.checksPaused && !onSchedules && <p className="hb-notice hb-paused-note">Automatic source checks paused. <Link to="/schedules">Resume on Schedules →</Link></p>}
            <DecisionNotices />
            {message && <div className="hb-receipt" role="status">{message}<button onClick={event => { moveFocus(event.currentTarget, pageHeading()); setMessage(""); }} aria-label="Dismiss message">×</button></div>}
            {phone && chat && <NeedsYouBanner />}
            {routes}
          </main>
        </div>
        </RequestActionsProvider>
        </Beside>
        </MascotPortrait>
        {phone && sectionNav}
        <CommandBar pages={pages} open={commandOpen} onClose={() => setCommandOpen(false)} bots={bots} coordinator={coordinator} demo={state.demo} onNewJob={newJob} />
      </Stage>
    </PortraitFaces></PortraitSlots>
  );
}
