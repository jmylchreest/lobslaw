import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { pages } from "../../pages";
import { Markdown } from "../../components/Markdown";
import { ChatButton } from "./ChatButton";
import { ChatPanel } from "./ChatPanel";
import { readPanelOpen, setPanelOpen } from "./settings";

const nothing = () => {};
const panel = () => renderToStaticMarkup(<ChatPanel hob={{ id: "pip", name: "Pip", role: "Reports" }} others={[{ id: "fern", name: "Fern" }]}
  onPick={nothing} onWiden={nothing} onClose={nothing}>thread</ChatPanel>);

afterEach(() => vi.unstubAllGlobals());

describe("the chat panel", () => {
  it("is a named landmark headed below the page heading", () => {
    const html = panel();
    expect(html).toMatch(/<aside[^>]*aria-label="Chat"/);
    expect(html).toContain(">Pip</h2>");
    expect(html).not.toContain("<h1");
    for (const name of ["Chat with Fern", "Widen chat", "Close chat"]) expect(html).toContain(name);
  });

  it("names its header button after the hob, and links where it cannot open", () => {
    const hob = { id: "pip", name: "Pip" };
    expect(renderToStaticMarkup(<ChatButton hob={hob} onOpen={nothing} title="Show chat" />)).toMatch(/<button[^>]*aria-label="Chat with Pip"/);
    const link = renderToStaticMarkup(<MemoryRouter><ChatButton hob={hob} to="/bots/pip" state={null} onFollow={nothing} /></MemoryRouter>);
    expect(link).toMatch(/<a[^>]*aria-label="Chat with Pip"[^>]*href="\/bots\/pip"/);
  });

  it("starts open and remembers being closed in this browser", () => {
    const stored = new Map<string, string>();
    vi.stubGlobal("localStorage", { getItem: (key: string) => stored.get(key) ?? null, setItem: (key: string, value: string) => stored.set(key, value), removeItem: (key: string) => stored.delete(key) });
    expect(readPanelOpen()).toBe(true);
    setPanelOpen(false);
    expect(readPanelOpen()).toBe(false);
    expect(stored.get("hob-chat-panel")).toBe("closed");
    setPanelOpen(true);
    expect(readPanelOpen()).toBe(true);
  });

  it("keeps the choice for the visit when storage is refused", () => {
    const refuse = () => { throw new Error("blocked"); };
    vi.stubGlobal("localStorage", { getItem: refuse, setItem: refuse, removeItem: refuse });
    setPanelOpen(false);
    expect(readPanelOpen()).toBe(false);
    setPanelOpen(true);
  });

  it("is on every page of the workshop but a hob's own chat and a job", () => {
    expect(pages.filter(page => page.chat).map(page => page.path)).toEqual(["/", "/jobs", "/hobs", "/artifacts", "/schedules", "/settings/delivery", "/inbox/:deliveryId", "/hobs/:botId", "/artifacts/:artifactId", "/jobs/new", "/schedules/monitor", "/settings/system", "/bots/new", "/approvals", "/approvals/:taskId", "/learned"]);
  });

  it("keeps a reply's top heading below the page's", () => {
    expect(renderToStaticMarkup(<Markdown># Title</Markdown>)).toContain('<h1 aria-level="2">Title</h1>');
  });
});
