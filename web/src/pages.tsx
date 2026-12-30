import { Navigate, useLocation, useParams } from "react-router-dom";
import { useDesk } from "./frame/DeskProvider";
import type { Page } from "./frame/page";
import { Conversation, JobDetail, LegacyAssignment, NotFound } from "./hearth/Hearth";
import { Board } from "./hearth/Board";
import { GiveJob, MonitorForm } from "./hearth/forms";
import { AllJobs, JobThreadView } from "./hearth/JobThread";
import { BOARD_PATH } from "./hearth/phone";
import { chatPath } from "./hearth/presentation";
import { usePhoneLayout } from "./hearth/WorkspaceHeader";
import { LearnedReviews } from "./routes/LearnedReviews";
import { inboxAddress, isOldChatLink } from "./lib/oldAddresses";
import { Files } from "./pages/files/Files";
import { Hob } from "./pages/hob/Hob";
import { Hobs } from "./pages/hobs/Hobs";
import { Home } from "./pages/home/Home";
import { DeliveryNote } from "./pages/report/DeliveryNote";
import { Report } from "./pages/report/Report";
import { SharedReport } from "./pages/report/SharedReport";
import { Schedules } from "./pages/schedules/Schedules";
import { Settings } from "./pages/settings/Settings";
import { SystemSettings } from "./pages/system-settings/SystemSettings";
import { NewBot } from "./routes/NewBot";
import { TaskApprovals } from "./routes/TaskApprovals";

function HomeAddress() {
  const { coordinator } = useDesk();
  const { search } = useLocation();
  return coordinator && isOldChatLink(search) ? <Navigate to={`${chatPath(coordinator.id)}${search}`} replace /> : <Home />;
}

function InboxAddress() {
  return <Navigate to={inboxAddress(useLocation().search)} replace />;
}

/** The old address of the lead's chat. */
function CoordinatorAddress() {
  const { coordinator, read } = useDesk();
  // The lead is not known until the hobs load.
  if (!coordinator && read.hobs === undefined) return null;
  return <Navigate to={`${chatPath(coordinator?.id)}${useLocation().search}`} replace />;
}

/** A delivery with a saved file reads as that report. */
function DeliveryAddress() {
  const { state } = useDesk();
  const { deliveryId } = useParams();
  const delivery = state.deliveries?.find(d => d.id === deliveryId);
  const artifact = state.artifacts?.find(a => a.id === delivery?.artifact && a.versions.length);
  return artifact ? <Navigate to={`/artifacts/${encodeURIComponent(artifact.id)}?version=${delivery!.version}`} replace /> : <DeliveryNote />;
}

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
  { path: "/", title: "Home", element: <HomeAddress />, detail: true, chat: () => undefined, menu: { icon: "home", label: "Home", tab: 1 } },
  { path: BOARD_PATH, title: "Board", element: <BoardPage />, menu: { icon: "board", label: "Board", tab: 2 } },
  { path: "/hobs", title: "Hobs", element: <Hobs />, chat: () => undefined, menu: { icon: "hobs", label: "Hobs", tab: 5 } },
  { path: "/artifacts", title: "Files", element: <Files />, chat: () => undefined, menu: { icon: "files", label: "Files", tab: 4 } },
  { path: "/schedules", title: "Schedules", element: <Schedules />, chat: () => undefined, menu: { icon: "clock", label: "Schedules", tab: 3 } },
  { path: "/threads", title: "Jobs", element: <AllJobs />, layout: "jobs", menu: { icon: "chat", label: "All jobs", search: false } },
  { path: "/settings/delivery", title: "Settings", element: <Settings />, chat: () => undefined, menu: { icon: "settings", label: "Settings" } },

  { path: "/inbox/:deliveryId", title: "Files", element: <DeliveryAddress />, parent: "/artifacts", detail: true, chat: ({ deliveryId }, desk) => desk.state.deliveries?.find(d => d.id === deliveryId)?.bot },
  { path: "/hobs/:botId", title: "Hobs", element: <Hob />, parent: "/hobs", detail: true, chat: ({ botId }) => botId },
  { path: "/jobs/:jobId", title: "Jobs", element: <JobDetail />, layout: "jobs", detail: true },
  { path: "/threads/:threadId", title: "Jobs", element: <JobThreadView />, layout: "chat", parent: "/" },
  { path: "/artifacts/:artifactId", title: "Files", element: <Report />, parent: "/artifacts", detail: true, chat: ({ artifactId }, desk) => desk.state.artifacts?.find(artifact => artifact.id === artifactId)?.bot },
  { path: "/shared/:artifactId", title: "Files", element: <SharedReport /> },
  { path: "/schedules/new", title: "Schedules", element: <NewSchedulePage />, parent: "/schedules" },
  { path: "/schedules/monitor", title: "Schedules", element: <MonitorForm />, parent: "/schedules" },
  { path: "/settings/system", title: "Settings", element: <SystemSettings />, chat: () => undefined, parent: "/settings/delivery" },
  { path: "/bots/new", title: "Add a hob", element: <AddHobPage /> },
  { path: "/bots/:botId", element: <Conversation />, layout: "chat", parent: "/" },
  { path: "/approvals", title: "Approvals", element: <TaskApprovals />, parent: "/" },
  { path: "/approvals/:taskId", title: "Approvals", element: <TaskApprovals />, parent: "/" },
  { path: "/learned", title: "Learned", element: <LearnedReviews /> },

  // Old addresses.
  { path: "/inbox", element: <InboxAddress /> },
  { path: "/coordinator", element: <CoordinatorAddress /> },
  { path: "/jobs/new", element: <LegacyAssignment /> },
  { path: "/settings", element: <Navigate to="/settings/delivery" replace /> },

  { path: "*", element: <NotFound />, bare: true },
];
