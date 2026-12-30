import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { pages } from "../pages";
import { Hearth } from "./Hearth";

vi.mock("../components/ChatSessions", () => ({ useChatSessions: () => ({ sessions: {} }) }));

beforeEach(() => vi.stubGlobal("localStorage", { getItem: () => null }));
afterEach(() => vi.unstubAllGlobals());

function workspace(path: string) {
  const html = renderToStaticMarkup(<MemoryRouter initialEntries={[path]}><Hearth pages={pages} /></MemoryRouter>);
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

it.each(["/", "/bots/fern", "/inbox", "/inbox/delivery", "/hobs/fern", "/artifacts/report", "/schedules/new"])("highlights only its own section at %s", path => {
  const links = [...workspace(path).matchAll(/<a [^>]*class="[^"]*\bactive\b[^"]*"[^>]*>/g)].map(match => match[0]);
  expect(links).toHaveLength(1);
  expect(links[0]).toContain(`href="${path === "/" || path.startsWith("/bots") ? "/" : "/" + path.split("/")[1]}"`);
  expect(links[0]).toContain('aria-current="page"');
});

// Settings lives in the account menu on desktop, so no section tab claims it.
it("highlights no section on Settings", () => {
  expect(workspace("/settings/delivery")).not.toMatch(/\bactive\b|aria-current/);
});
