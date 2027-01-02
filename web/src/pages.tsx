import { Navigate, useLocation, useParams } from "react-router-dom";
import { useDesk } from "./frame/DeskProvider";
import type { Page } from "./frame/page";
import { Conversation, NotFound } from "./frame/Hearth";
import { chatPath } from "./lib/presentation";
import { inboxAddress, isOldChatLink, jobsAddress } from "./lib/oldAddresses";
import { AddHobPage } from "./pages/add-hob/AddHobPage";
import { Learned } from "./pages/learned/Learned";
import { Files } from "./pages/files/Files";
import { Hob } from "./pages/hob/Hob";
import { Hobs } from "./pages/hobs/Hobs";
import { Home } from "./pages/home/Home";
import { Job } from "./pages/job/Job";
import { Jobs } from "./pages/jobs/Jobs";
import { NewJob } from "./pages/new-job/NewJob";
import { DeliveryNote } from "./pages/report/DeliveryNote";
import { Report } from "./pages/report/Report";
import { SharedReport } from "./pages/report/SharedReport";
import { Schedules } from "./pages/schedules/Schedules";
import { Settings } from "./pages/settings/Settings";
import { SystemSettings } from "./pages/system-settings/SystemSettings";
import { Request } from "./pages/request/Request";
import { Requests } from "./pages/requests/Requests";
import { Watch } from "./pages/watch/Watch";

function HomeAddress() {
  const { coordinator } = useDesk();
  const { search } = useLocation();
  return coordinator && isOldChatLink(search) ? <Navigate to={`${chatPath(coordinator.id)}${search}`} replace /> : <Home />;
}

function FilesAddress() {
  return <Navigate to={`/artifacts${useLocation().search}`} replace />;
}

function InboxAddress() {
  return <Navigate to={inboxAddress(useLocation().search)} replace />;
}

function OldJobsAddress({ from }: { from: "board" | "all" }) {
  return <Navigate to={jobsAddress(from, useLocation().search)} replace />;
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

// Each visit reads what arrived; tidying its address is the same visit.
function NewJobPage() {
  const { key, state } = useLocation();
  return <NewJob key={(state as { visit?: string } | null)?.visit ?? key} />;
}

function OldSchedulePage() {
  const { search } = useLocation();
  const query = new URLSearchParams(search);
  // New schedule meant a daily one unless it said otherwise.
  if (!query.has("cadence") && !query.has("example")) query.set("cadence", "daily");
  return <Navigate to={{ pathname: "/jobs/new", search: `?${query}` }} replace />;
}

function WatchPage() {
  const { search } = useLocation();
  return <Watch key={search} />;
}

/** Every page. More and search list them in this order. */
export const pages: readonly Page[] = [
  { path: "/", title: "Home", element: <HomeAddress />, detail: true, chat: () => undefined, menu: { icon: "home", label: "Home", tab: 1, phone: true } },
  { path: "/jobs", title: "Jobs", element: <Jobs />, chat: () => undefined, menu: { icon: "jobs", label: "Jobs", tab: 2, phone: true } },
  { path: "/artifacts", title: "Files", element: <Files />, chat: () => undefined, menu: { icon: "files", label: "Files", tab: 4, phone: true } },
  { path: "/approvals", title: "Requests", element: <Requests />, parent: "/", chat: () => undefined, menu: { icon: "inbox", label: "Requests" } },
  { path: "/schedules", title: "Schedules", element: <Schedules />, chat: () => undefined, menu: { icon: "clock", label: "Schedules", tab: 3 } },
  { path: "/hobs", title: "Hobs", element: <Hobs />, chat: () => undefined, menu: { icon: "hobs", label: "Hobs", tab: 5 } },
  { path: "/learned", title: "Learned", element: <Learned />, parent: "/hobs", chat: () => undefined, menu: { icon: "book", label: "Learned" } },
  { path: "/settings/delivery", title: "Settings", element: <Settings />, chat: () => undefined, menu: { icon: "settings", label: "Settings" } },

  { path: "/inbox/:deliveryId", title: "Files", element: <DeliveryAddress />, parent: "/artifacts", detail: true, chat: ({ deliveryId }, desk) => desk.state.deliveries?.find(d => d.id === deliveryId)?.bot },
  { path: "/hobs/:botId", title: "Hobs", element: <Hob />, parent: "/hobs", detail: true, chat: ({ botId }) => botId },
  { path: "/jobs/:jobId", title: "Jobs", element: <Job />, parent: "/jobs", detail: true },
  { path: "/threads/:threadId", title: "Jobs", element: <Job />, parent: "/jobs", detail: true },
  { path: "/artifacts/:artifactId", title: "Files", element: <Report />, parent: "/artifacts", detail: true, chat: ({ artifactId }, desk) => desk.state.artifacts?.find(artifact => artifact.id === artifactId)?.bot },
  { path: "/shared/:artifactId", title: "Files", element: <SharedReport /> },
  { path: "/jobs/new", title: "New job", element: <NewJobPage />, parent: "/jobs", chat: () => undefined },
  { path: "/schedules/monitor", title: "Watch for a change", element: <WatchPage />, parent: "/schedules", chat: () => undefined },
  { path: "/settings/system", title: "Settings", element: <SystemSettings />, chat: () => undefined, parent: "/settings/delivery" },
  { path: "/bots/new", title: "Add a hob", element: <AddHobPage />, parent: "/hobs", chat: () => undefined },
  { path: "/bots/:botId", element: <Conversation />, layout: "chat", parent: "/" },
  { path: "/approvals/:taskId", title: "Requests", element: <Request />, parent: "/", detail: true, chat: ({ taskId }, desk) => desk.taskRecords.find(task => task.id === taskId)?.actor.replace(/^bot:/, "") },

  // Old addresses.
  { path: "/files", element: <FilesAddress /> },
  { path: "/inbox", element: <InboxAddress /> },
  { path: "/coordinator", element: <CoordinatorAddress /> },
  { path: "/schedules/new", element: <OldSchedulePage /> },
  { path: "/board", element: <OldJobsAddress from="board" /> },
  { path: "/threads", element: <OldJobsAddress from="all" /> },
  { path: "/settings", element: <Navigate to="/settings/delivery" replace /> },

  { path: "*", element: <NotFound />, bare: true },
];
