import { useEffect, useState } from "react";
import { Link, Route, Routes, useLocation, useMatch } from "react-router-dom";
import { MascotPortrait } from "../components/Mascot";
import { ApprovalDrawerProvider } from "../hearth/ApprovalDrawer";
import { isDockShortcut } from "../hearth/boardCards";
import { CommandBar } from "../hearth/CommandBar";
import { isCommandShortcut } from "../hearth/commandItems";
import { PortraitSlots, renderHearthPortrait, workshopPortraits } from "../hearth/HobPortrait";
import { Icon } from "../hearth/Icon";
import { NewJob } from "../hearth/NewJob";
import { pageTitle } from "../hearth/pageTitle";
import { NeedsYouBanner, PhoneChips } from "../hearth/PhoneBar";
import { botName } from "../hearth/presentation";
import { usePhoneLayout, WorkspaceHeader } from "../hearth/WorkspaceHeader";
import { AccountMenu, HomeWordmark, WorkspaceIdentity } from "../hearth/WorkspaceIdentity";
import { Button } from "../ui/button";
import { Beside } from "./beside";
import { useFrameDesk } from "./DeskProvider";
import { Opening, Unreachable } from "./gates";
import { HobList } from "./HobList";
import { Menu } from "./Menu";
import { matchPage, type Page } from "./page";
import { Stage } from "./Stage";
import { useChatBeside } from "./useChatBeside";

const applePlatform = () => typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform);

export function AppFrame({ pages }: { pages: readonly Page[] }) {
  const { state, error, retry, message, setMessage, groups, team, setGroup, userName, bots, coordinator, inbox: summary, approvals: teamApprovals, work, threads, mutate, newJob, jobDraft, jobAttempts, keepJob, closeJob, setDock, dock, setTopActions, prefSaving } = useFrameDesk();
  // Schedules has its own pause note.
  const onSchedules = !!useMatch({ path: "/schedules", end: true });
  const [commandOpen, setCommandOpen] = useState(false);
  const onBoard = !!useMatch({ path: "/board", end: true });
  const location = useLocation();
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
  const { botId, threadId } = match?.params ?? {};
  const chat = page?.layout === "chat";
  const home = chat && !botId && !threadId;
  const chatBot = chat ? botId : undefined;
  const wide = !page?.layout;
  const mobileDetail = !!page?.detail;
  const place = threadId ? threads.find(t => t.id === threadId)?.title : botId && botName(bots, botId);
  const title = pageTitle(page?.title, summary.needsYou, place);
  const phone = usePhoneLayout();
  const aside = useChatBeside(page, match?.params ?? {});
  const docking = onBoard && !phone;
  useEffect(() => {
    if (!docking) return;
    const toggle = (event: KeyboardEvent) => {
      if (!isDockShortcut(event)) return;
      event.preventDefault();
      setDock(open => !open);
    };
    document.addEventListener("keydown", toggle);
    return () => document.removeEventListener("keydown", toggle);
  }, [docking]);
  const sectionNav = <Menu pages={pages} phone={phone} page={page} onSearch={() => setCommandOpen(true)} />;

  const routes = <Routes>{pages.map(page => <Route key={page.path} path={page.path} element={page.element} />)}</Routes>;
  if (!state) return <Stage><title>{title}</title>{error ? <Unreachable detail={error} onRetry={retry} /> : <Opening />}</Stage>;
  if (page?.bare) return <Stage><title>{title}</title>{routes}</Stage>;

  return (
    <PortraitSlots value={workshopPortraits(bots)}>
      <title>{title}</title>
      <Stage className={`${mobileDetail ? "hb-focused " : ""}${chat ? "hb-chat-workspace" : ""}`.trim()}>
        <a className="hb-skip" href="#hearth-main">Skip to content</a>
        {phone ? <WorkspaceHeader groups={groups} team={team} onGroupChange={setGroup} actionsRef={setTopActions}>
          <PhoneChips bots={bots} coordinator={coordinator} state={state} approvals={teamApprovals} work={work} inbox={summary} threads={threads}
            currentBot={home ? coordinator?.id : chatBot} currentThread={threadId} />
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
              {docking && <button type="button" className="hb-dock-toggle" aria-pressed={dock} aria-keyshortcuts="Meta+J Control+J" onClick={() => setDock(open => !open)}>
                <Icon name="chat" size={14}/><span>Chat</span><kbd aria-hidden="true">{applePlatform() ? "⌘J" : "Ctrl J"}</kbd>
              </button>}
              <AccountMenu name={userName} demo={state.demo} groups={groups} team={team} onGroupChange={setGroup} settled={prefSaving.settled}/>
            </div>
          </header>
        )}
        <MascotPortrait value={renderHearthPortrait}>
        <Beside value={aside.beside}>
        <ApprovalDrawerProvider decideSample={(job, action) => mutate(`jobs/${encodeURIComponent(job)}`, { action })} announce={setMessage} botName={id => botName(bots, id)} quietSample={state.demo && !state.chatStarted}
          threadPath={id => id === aside.shown ? location.pathname : id === coordinator?.id ? "/" : `/bots/${encodeURIComponent(id)}`}>
        <div className={`hb-layout${aside.panel ? " with-chat" : wide ? " wide" : ""}`}>
          {!phone && !wide && <HobList current={chatBot} home={home} thread={threadId} onSchedules={onSchedules} />}
          {aside.panel}
          <main id="hearth-main" tabIndex={-1}>
            {error && <div className="hb-notice" role="alert">Latest status unavailable. {error} <Button onClick={retry}>Retry</Button></div>}
            {/* Only phones show this. Elsewhere it is under the hob list. */}
            {state.prefs.checksPaused && !onSchedules && <p className="hb-notice hb-paused-note">Automatic source checks paused. <Link to="/schedules">Resume on Schedules →</Link></p>}
            {message && <div className="hb-receipt" role="status">{message}<button onClick={() => setMessage("")} aria-label="Dismiss message">×</button></div>}
            {phone && chat && <NeedsYouBanner />}
            {routes}
            {jobDraft && <NewJob initial={jobDraft} attempts={jobAttempts} onDraft={keepJob} onClose={closeJob} />}
          </main>
        </div>
        </ApprovalDrawerProvider>
        </Beside>
        </MascotPortrait>
        {phone && sectionNav}
        <CommandBar pages={pages} open={commandOpen} onClose={() => setCommandOpen(false)} bots={bots} coordinator={coordinator} demo={state.demo} onNewJob={newJob} />
      </Stage>
    </PortraitSlots>
  );
}
