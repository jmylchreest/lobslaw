import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { menuPages, morePages, type Page } from "./frame/page";
import { commandGroups, commandKey } from "./frame/commandItems";
import { Hearth } from "./frame/Hearth";
import { MoreSheet } from "./frame/MoreSheet";
import type { Snapshot } from "./lib/model";
import { pages } from "./pages";
import { PanelPage } from "./templates/panel-page";

const harness = vi.hoisted(() => ({ index: 0, values: [] as unknown[], phone: false, redirect: undefined as { to: string; replace?: boolean } | undefined }));
vi.mock("react-router-dom", async original => ({
  ...await original<typeof import("react-router-dom")>(),
  Navigate: (props: { to: string; replace?: boolean }) => { harness.redirect = props; return null; },
}));
vi.mock("./frame/useSettled", () => ({ useSettled: () => true }));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useState: (initial: unknown) => {
    const index = harness.index++;
    return [index in harness.values ? harness.values[index] : typeof initial === "function" ? initial() : initial, vi.fn()];
  },
}));
vi.mock("./components/ChatSessions", () => ({ useChatSessions: () => ({ sessions: {} }), useChatAsks: () => ({}), useChatReports: () => ({ reports: {}, attach: () => {} }) }));
vi.mock("./frame/WorkspaceHeader", async original => ({ ...await original<typeof import("./frame/WorkspaceHeader")>(), usePhoneLayout: () => harness.phone }));

const sample: Page = { path: "/sample-page", title: "Sample page", menu: { icon: "files", label: "Sample page", tab: 7 }, element: <h1>Sample page body</h1> };
const withSample = [...pages, sample];
const state = { jobs: [], artifacts: [], deliveries: [], schedules: [], monitors: [], demo: true, last: "", now: "", prefs: { timezone: "UTC" } } as unknown as Snapshot;

beforeEach(() => { harness.redirect = undefined; vi.stubGlobal("localStorage", { getItem: () => null }); });
afterEach(() => { harness.phone = false; vi.unstubAllGlobals(); });

function render(path: string, snapshot = state, list = withSample) {
  harness.index = 0;
  harness.values = [false, [], [], snapshot, [], [{ id: "ours", name: "Hollow Lane workshop", is_default: true }], "user:james", "James", "", "", ""];
  return renderToStaticMarkup(<MemoryRouter initialEntries={[path]}><Hearth pages={list} /></MemoryRouter>);
}

const templatesDrawn = (html: string) => html.match(/class="hb-(page-layout|gate-card)"/g)?.length ?? 0;

// Views a page picks from its address.
const views: Record<string, string[]> = {
  "/artifacts": ["?show=unread", "?show=archived"],
  "/artifacts/:artifactId": ["?version=1", "?section=share", "?section=followup"],
};

it("draws one template at every address and view built from pages/", () => {
  const built = Object.values(import.meta.glob<Record<string, unknown>>(["./pages/*/*.tsx", "!./pages/*/*.test.tsx"], { eager: true })).flatMap(module => Object.values(module));
  const moved = pages.filter(page => built.includes((page.element as { type?: unknown }).type));
  const report = { id: "sample", title: "Sample report", bot: "pip", team: "ours", versions: [{ number: 1, text: "Ready", date: "2026-12-30T09:00:00Z", job: "", files: [] }] };
  // Home and a delivery sit behind a redirect in the list.
  const addresses = ["/", "/inbox/sample", ...moved.flatMap(({ path }) => ["", ...views[path] ?? []].map(view => path.replace(/:\w+/, "sample") + view))];
  expect(addresses).toContain("/artifacts?show=archived");
  for (const address of addresses) for (const snapshot of [state, { ...state, artifacts: [report] }]) {
    expect(templatesDrawn(render(address, snapshot)), address).toBe(1);
  }
});

it("says why a report whose Inbox entry was cleared cannot be restored", () => {
  const artifacts = [{ id: "sample", title: "Sample report", bot: "pip", team: "ours", versions: [{ number: 1, text: "Ready", date: "2026-12-30T09:00:00Z", job: "", files: [] }] }];
  const entry = { id: "sample", kind: "result", text: "", artifact: "sample", title: "Sample report", bot: "pip", team: "ours", date: "2026-12-30T09:00:00Z", read: true, archived: true };
  expect(render("/artifacts/sample", { ...state, artifacts })).toContain("stays under Archived");
  expect(render("/artifacts/sample", { ...state, artifacts, deliveries: [entry] })).not.toContain("stays under Archived");
});

it("notices a template hidden inside another component", () => {
  const Hidden = () => <PanelPage title="Second">b</PanelPage>;
  const twice: Page = { ...sample, element: <PanelPage title="First"><Hidden /></PanelPage> };
  expect(templatesDrawn(render(twice.path, state, [twice]))).toBe(2);
});

it("draws a page added to the list at its address, titled and lit in the header", () => {
  const html = render("/sample-page");
  expect(html).toContain("<h1>Sample page body</h1>");
  expect(html).toContain("<title>Sample page · Hob</title>");
  const tabs = html.match(/<nav class="hb-tabs" aria-label="Sections">(.*?)<\/nav>/s)![1];
  expect(tabs).toMatch(/<a [^>]*aria-current="page"[^>]*href="\/sample-page"[^>]*><svg.*?<\/svg><span>Sample page<\/span><\/a>/);
});

it("puts it under More on a phone, past the tabs the bar holds", () => {
  harness.phone = true;
  const bar = render("/sample-page").match(/<nav class="hb-tabbar".*?<\/nav>/s)![0];
  expect(bar).not.toContain('href="/sample-page"');
  expect(bar).toMatch(/<button type="button" class="active" aria-haspopup="dialog"/);
  harness.values = [];
  const sheet = renderToStaticMarkup(<MemoryRouter><MoreSheet name="" demo places={morePages(withSample)} page={sample} onClose={vi.fn()} onSearch={vi.fn()} /></MemoryRouter>);
  expect(sheet).toMatch(/<a [^>]*aria-current="page"[^>]*href="\/sample-page"/);
});

it("puts Ask in the middle of the phone bar, between Jobs and Files", () => {
  harness.phone = true;
  const bar = render("/").match(/<nav class="hb-tabbar".*?<\/nav>/s)![0];
  const stops = [...bar.matchAll(/<(a|button)\b[^>]*?(?:href="([^"]+)"|aria-haspopup)/g)].map(([, tag, href]) => tag === "button" ? "More" : href);
  expect(stops).toHaveLength(5);
  expect(stops.slice(0, 2)).toEqual(["/", "/jobs"]);
  expect(stops[2]).toMatch(/^\/(bots\/|hobs$)/);
  expect(stops.slice(3)).toEqual(["/artifacts", "More"]);
  expect(bar).toMatch(/class="hb-tab-ask" aria-label="(Ask [^"]+|Add a hob to ask)"/);
});

it("lists it under Go to in the search bar", () => {
  const [goTo] = commandGroups({ pages: withSample, text: "sample", bots: [], demo: true, theme: "light", workspace: { status: "idle" } });
  expect(goTo.label).toBe("Go to");
  expect(goTo.options).toMatchObject([{ key: "page:/sample-page", label: "Sample page", to: "/sample-page" }]);
});

it("keeps pages with near-identical labels apart in search", () => {
  const twins: Page[] = ["Job Report", "Job-Report"].map((label, i) => ({ ...sample, path: `/report-${i}`, menu: { icon: "files", label } }));
  const [goTo] = commandGroups({ pages: twins, text: "job", bots: [], demo: true, theme: "light", workspace: { status: "idle" } });
  const [first, second] = goTo.options;
  expect(commandKey("ArrowDown", goTo.options, first.key)).toEqual({ active: second.key });
  expect(commandKey("Enter", goTo.options, second.key)).toEqual({ activate: second });
  expect(second).toMatchObject({ to: "/report-1" });
});

it("gives each page its own address and each parent a place in the menu", () => {
  const paths = pages.map(page => page.path);
  expect(new Set(paths).size).toBe(paths.length);
  const menu = new Set(menuPages(pages).map(page => page.path));
  for (const page of pages) if (page.parent) expect(menu, page.path).toContain(page.parent);
});

it.each(["", "?show=unread", "?show=archived&tag=a%2Fb&tag=c"])("redirects /files%s to Files, preserving its query", search => {
  render(`/files${search}`);
  expect(harness.redirect).toMatchObject({ to: `/artifacts${search}`, replace: true });
});
