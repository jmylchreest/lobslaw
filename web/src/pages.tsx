import { Navigate, useLocation } from "react-router-dom";
import { useDesk } from "./frame/DeskProvider";
import type { Page } from "./frame/page";
import { Conversation, HobProfile, Inbox, JobDetail, LegacyAssignment, NotFound } from "./hearth/Hearth";
import { Board } from "./hearth/Board";
import { GiveJob, MonitorForm } from "./hearth/forms";
import { AllJobs, JobThreadView } from "./hearth/JobThread";
import { BOARD_PATH } from "./hearth/phone";
import { Team } from "./hearth/Team";
import { usePhoneLayout } from "./hearth/WorkspaceHeader";
import { LearnedReviews } from "./routes/LearnedReviews";
import { Files } from "./pages/files/Files";
import { Report } from "./pages/report/Report";
import { SharedReport } from "./pages/report/SharedReport";
import { Schedules } from "./pages/schedules/Schedules";
import { Settings } from "./pages/settings/Settings";
import { SystemSettings } from "./pages/system-settings/SystemSettings";
import { NewBot } from "./routes/NewBot";
import { TaskApprovals } from "./routes/TaskApprovals";

function BoardPage() {
  const { dock, setDock } = useDesk();
  const phone = usePhoneLayout();
  return <Board dock={!phone && dock} onDock={setDock} />;
}

// A new key each visit clears the form.
function NewSchedulePage() {
  const { key } = useLocation();
  return <GiveJob key={key} />;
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
  { path: "/schedules/new", title: "Schedules", element: <NewSchedulePage />, parent: "/schedules" },
  { path: "/schedules/monitor", title: "Schedules", element: <MonitorForm />, parent: "/schedules" },
  { path: "/settings/system", title: "Settings", element: <SystemSettings />, chat: () => undefined, parent: "/settings/delivery" },
  { path: "/bots/new", title: "Add a hob", element: <AddHobPage /> },
  { path: "/bots/:botId", element: <Conversation />, layout: "chat", parent: "/" },
  { path: "/approvals", title: "Approvals", element: <TaskApprovals />, parent: "/inbox" },
  { path: "/approvals/:taskId", title: "Approvals", element: <TaskApprovals />, parent: "/inbox" },
  { path: "/learned", title: "Learned", element: <LearnedReviews /> },

  // Old addresses.
  { path: "/coordinator", element: <Navigate to="/" replace /> },
  { path: "/jobs/new", element: <LegacyAssignment /> },
  { path: "/settings", element: <Navigate to="/settings/delivery" replace /> },

  { path: "*", element: <NotFound />, bare: true },
];
