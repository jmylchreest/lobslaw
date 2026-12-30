import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { pages } from "../pages";
import { Hearth } from "./Hearth";
import type { Snapshot } from "./model";

vi.mock("../components/ChatSessions", () => ({ useChatSessions: () => ({ sessions: {} }), useChatAsks: () => ({}), useChatReports: () => ({ reports: {}, attach: () => {} }) }));

const harness = vi.hoisted(() => ({ index: 0, values: [] as unknown[] }));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useState: (initial: unknown) => {
    const index = harness.index++;
    return [index in harness.values ? harness.values[index] : typeof initial === "function" ? initial() : initial, vi.fn()];
  },
}));
const loaded = { jobs: [], artifacts: [], deliveries: [], schedules: [], monitors: [], demo: true, last: "", now: "", prefs: { timezone: "UTC" } } as unknown as Snapshot;

beforeEach(() => vi.stubGlobal("localStorage", { getItem: () => null }));
afterEach(() => vi.unstubAllGlobals());

function render(path: string, state?: Snapshot, error = "") {
  harness.index = 0;
  harness.values = [false, [], [], state, [], [], "", "", "", error, ""];
  return renderToStaticMarkup(<MemoryRouter initialEntries={[path]}><Hearth pages={pages} /></MemoryRouter>);
}

function workspace(path: string) {
  const html = render(path, loaded);
  return html.match(/<nav class="hb-tabs" aria-label="Sections">(.*?)<\/nav>/s)![1];
}

it("puts Chat, Board, Inbox, Schedules, Files and Team in the header tabs, in that order", () => {
  expect([...workspace("/hobs").matchAll(/<a [^>]*href="([^"]+)"/g)].map(match => match[1])).toEqual(["/", "/board", "/inbox", "/schedules", "/artifacts", "/hobs"]);
  const link = workspace("/hobs").match(/<a [^>]*href="\/hobs"[^>]*>.*?<\/a>/s)![0];
  expect(link).toContain("<span>Team</span>");
  expect(link).toContain('aria-current="page"');
});

it.each(["/approvals", "/approvals/request"])("highlights Inbox on %s without calling it the current page", path => {
  const inbox = workspace(path).match(/<a [^>]*href="\/inbox"[^>]*>/)![0];
  expect(inbox).toContain('class="active"');
  expect(inbox).not.toContain("aria-current");
});

it.each(["/", "/bots/fern", "/inbox", "/inbox/delivery", "/hobs/fern", "/artifacts/report", "/schedules/monitor"])("highlights only its own section at %s", path => {
  const links = [...workspace(path).matchAll(/<a [^>]*class="[^"]*\bactive\b[^"]*"[^>]*>/g)].map(match => match[0]);
  expect(links).toHaveLength(1);
  expect(links[0]).toContain(`href="${path === "/" || path.startsWith("/bots") ? "/" : "/" + path.split("/")[1]}"`);
  expect(links[0]).toContain('aria-current="page"');
});

// Settings lives in the account menu on desktop, so no section tab claims it.
it("highlights no section on Settings", () => {
  expect(workspace("/settings/delivery")).not.toMatch(/\bactive\b|aria-current/);
});

it("shows only the scenery and a line of text until the first load", () => {
  const html = render("/inbox");
  expect(html).toContain("Opening the workshop</p>");
  expect(html).not.toContain("<nav");
});

it("offers another try when the first load fails", () => {
  const html = render("/", undefined, "Failed to fetch");
  expect(html).toContain("We can’t reach Hob</h1>");
  expect(html).toContain("Failed to fetch");
  expect(html).toContain("Try now</button>");
});

it("keeps the page and says so when a later load fails", () => {
  const html = render("/schedules", loaded, "Failed to fetch");
  expect(html).toContain("Latest status unavailable. Failed to fetch");
  expect(html).toContain('<nav class="hb-tabs"');
});

it("drops the menu on an address with no page", () => {
  const html = render("/no-such-page", loaded);
  expect(html).toContain("Nothing here</h1>");
  expect(html).not.toContain("<nav");
});
