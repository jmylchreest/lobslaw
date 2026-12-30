import { Navigate, useLocation } from "react-router-dom";
import { useDesk } from "./frame/DeskProvider";
import type { Page } from "./frame/page";
import { Conversation, HobProfile, Inbox, JobDetail, NotFound } from "./hearth/Hearth";
import { Board } from "./hearth/Board";
import { AllJobs, JobThreadView } from "./hearth/JobThread";
import { BOARD_PATH } from "./hearth/phone";
import { Team } from "./hearth/Team";
import { usePhoneLayout } from "./hearth/WorkspaceHeader";
import { LearnedReviews } from "./routes/LearnedReviews";
import { Files } from "./pages/files/Files";
import { NewJob } from "./pages/new-job/NewJob";
import { Report } from "./pages/report/Report";
import { SharedReport } from "./pages/report/SharedReport";
import { Schedules } from "./pages/schedules/Schedules";
import { Settings } from "./pages/settings/Settings";
import { SystemSettings } from "./pages/system-settings/SystemSettings";
import { Watch } from "./pages/watch/Watch";
import { NewBot } from "./routes/NewBot";
import { TaskApprovals } from "./routes/TaskApprovals";

function BoardPage() {
  const { dock, setDock } = useDesk();
  const phone = usePhoneLayout();
  return <Board dock={!phone && dock} onDock={setDock} />;
}

// A new key each visit, or a cleared draft, reads the draft afresh.
function NewJobPage() {
  const { key } = useLocation();
  const { jobForm } = useDesk();
  return <NewJob key={`${key}:${jobForm.round}`} />;
}

function OldSchedulePage() {
  const { search, state } = useLocation();
  const query = new URLSearchParams(search);
  // New schedule meant a daily one unless it said otherwise.
  if (!query.has("cadence") && !query.has("example")) query.set("cadence", "daily");
  return <Navigate to={{ pathname: "/jobs/new", search: `?${query}` }} state={state} replace />;
}

function WatchPage() {
  const { search } = useLocation();
  return <Watch key={search} />;
}

function AddHobPage() {
  const { team, reloadTeam } = useDesk();
  return <NewBot hearth group={team} onCreated={reloadTeam} />;
}

/** Every page. More and search list them in this order. */
export const pages: readonly Page[] = [
  { path: "/", element: <Conversation />, layout: "chat", menu: { icon: "chat", label: "Chat", tab: 1, search: "Main chat" } },
  { path: BOARD_PATH, title: "Board", element: <BoardPage />, menu: { icon: "board", label: "Board", tab: 2 } },
  { path: "/inbox", title: "Inbox", element: <Inbox />, menu: { icon: "inbox", label: "Inbox", tab: 3 } },
  { path: "/hobs", title: "Team", element: <Team />, menu: { icon: "hobs", label: "Team", tab: 6 } },
  { path: "/artifacts", title: "Files", element: <Files />, chat: () => undefined, menu: { icon: "files", label: "Files", tab: 5 } },
  { path: "/schedules", title: "Schedules", element: <Schedules />, chat: () => undefined, menu: { icon: "clock", label: "Schedules", tab: 4 } },
  { path: "/threads", title: "Jobs", element: <AllJobs />, layout: "jobs", menu: { icon: "chat", label: "All jobs", search: false } },
  { path: "/settings/delivery", title: "Settings", element: <Settings />, chat: () => undefined, menu: { icon: "settings", label: "Settings" } },

  { path: "/inbox/:deliveryId", title: "Inbox", element: <Inbox />, parent: "/inbox", detail: true },
  { path: "/hobs/:botId", title: "Team", element: <HobProfile />, parent: "/hobs", detail: true },
  { path: "/jobs/:jobId", title: "Jobs", element: <JobDetail />, layout: "jobs", detail: true },
  { path: "/threads/:threadId", title: "Jobs", element: <JobThreadView />, layout: "chat", parent: "/" },
  { path: "/artifacts/:artifactId", title: "Files", element: <Report />, parent: "/artifacts", detail: true, chat: ({ artifactId }, desk) => desk.state.artifacts?.find(artifact => artifact.id === artifactId)?.bot },
  { path: "/shared/:artifactId", title: "Files", element: <SharedReport /> },
  { path: "/jobs/new", title: "New job", element: <NewJobPage />, parent: BOARD_PATH, chat: () => undefined },
  { path: "/schedules/monitor", title: "Watch for a change", element: <WatchPage />, parent: "/schedules", chat: () => undefined },
  { path: "/settings/system", title: "Settings", element: <SystemSettings />, chat: () => undefined, parent: "/settings/delivery" },
  { path: "/bots/new", title: "Add a hob", element: <AddHobPage /> },
  { path: "/bots/:botId", element: <Conversation />, layout: "chat", parent: "/" },
  { path: "/approvals", title: "Approvals", element: <TaskApprovals />, parent: "/inbox" },
  { path: "/approvals/:taskId", title: "Approvals", element: <TaskApprovals />, parent: "/inbox" },
  { path: "/learned", title: "Learned", element: <LearnedReviews /> },

  // Old addresses.
  { path: "/coordinator", element: <Navigate to="/" replace /> },
  { path: "/schedules/new", element: <OldSchedulePage /> },
  { path: "/settings", element: <Navigate to="/settings/delivery" replace /> },

  { path: "*", element: <NotFound />, bare: true },
];
