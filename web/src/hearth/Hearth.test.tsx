import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { Hearth } from "./Hearth";

vi.mock("../components/ChatSessions", () => ({ useChatSessions: () => ({ sessions: {} }) }));

beforeEach(() => vi.stubGlobal("localStorage", { getItem: () => null }));
afterEach(() => vi.unstubAllGlobals());

function workspace(path: string) {
  const html = renderToStaticMarkup(<MemoryRouter initialEntries={[path]}><Hearth /></MemoryRouter>);
  return html.match(/<nav class="hb-workspace-links"[^>]*>(.*?)<\/nav>/s)![1];
}

it("shows the Hobs roster in the shared desktop and phone navigation", () => {
  const link = workspace("/hobs").match(/<a [^>]*href="\/hobs"[^>]*>.*?<\/a>/s)![0];
  expect(link).not.toContain("mobile-only");
  expect(link).toContain('class="hb-desktop-name">Hobs</span>');
  expect(link).toContain('class="hb-mobile-name">Hobs</span>');
  expect(link).toContain('aria-current="page"');
});

it.each(["/approvals", "/approvals/request"])("does not highlight Inbox on %s", path => {
  const inbox = workspace(path).match(/<a [^>]*href="\/inbox"[^>]*>/)![0];
  expect(inbox).not.toContain("active");
  expect(inbox).not.toContain("aria-current");
});

it.each(["/inbox", "/inbox/delivery", "/hobs/fern", "/artifacts/report", "/schedules/new", "/settings/delivery"])("highlights only its own section at %s", path => {
  const links = [...workspace(path).matchAll(/<a [^>]*class="[^"]*\bactive\b[^"]*"[^>]*>/g)].map(match => match[0]);
  expect(links).toHaveLength(1);
  expect(links[0]).toContain(`href="${path.startsWith("/settings") ? "/settings/delivery" : "/" + path.split("/")[1]}"`);
  expect(links[0]).toContain('aria-current="page"');
});
