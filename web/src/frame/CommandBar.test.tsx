import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { CommandPanel } from "./CommandBar";
import type { CommandGroup, CommandOption, WorkspaceState } from "./commandItems";

vi.mock("react-router-dom", () => ({ useNavigate: () => vi.fn() }));

const hostile: CommandOption = {
  kind: "result", key: "result-artifact-x", icon: "files", meta: "File · Fern · 8 Dec",
  result: { type: "artifact", id: "x", title: "**Bold** [link](https://evil.example) <img src=x onerror=alert(1)>", snippet: "abc‮evil⁦ tail", link: "/artifacts/x", bot: "fern", date: "2026-12-08T17:10:00Z" },
};
const ask: CommandOption = { kind: "ask", key: "ask", text: "what‮ changed", who: "Bracken" };
const render = (groups: CommandGroup[], workspace: WorkspaceState, active?: string) => renderToStaticMarkup(
  <CommandPanel text="pricing" onText={() => {}} onKeyDown={() => {}} groups={groups} ask={ask} active={active}
    onActive={() => {}} onActivate={() => {}} workspace={workspace} />,
);

describe("CommandPanel", () => {
  const groups: CommandGroup[] = [{ key: "workspace", label: "Workspace", options: [hostile] }];
  const html = render(groups, { status: "done", results: [hostile.kind === "result" ? hostile.result : never()] }, hostile.key);

  it("renders titles and snippets as isolated plain text, never as Markdown or HTML", () => {
    expect(html).toContain("<bdi>**Bold** [link](https://evil.example) &lt;img src=x onerror=alert(1)&gt;</bdi>");
    expect(html).toContain("<bdi>abc‮evil⁦ tail</bdi>");
    expect(html).not.toMatch(/<(strong|a|img)\b/);
    expect(html).toContain("<small><bdi>File · Fern · 8 Dec</bdi></small>");
    expect(html).toContain("<b>Ask Bracken:</b> <bdi>what‮ changed</bdi>");
  });

  it("is a combobox over a grouped listbox with the active option announced", () => {
    const listId = html.match(/role="listbox" id="([^"]+)"/)![1];
    const optionId = html.match(/<li id="([^"]+)" role="option" aria-selected="true"/)![1];
    expect(html).toContain(`role="combobox" aria-expanded="true" aria-controls="${listId}"`);
    expect(html).toContain(`aria-activedescendant="${optionId}"`);
    expect(html).toMatch(/<ul role="group" aria-labelledby="([^"]+)"><li role="presentation" id="\1" class="hb-eyebrow hb-command-label">Workspace<\/li>/);
    expect(html.match(/role="option"/g)).toHaveLength(2);
    expect(html).toContain('role="status" aria-live="polite">1 result</p>');
  });

  it("shows the Workspace group's states as notes, not options", () => {
    const empty: CommandGroup[] = [{ key: "workspace", label: "Workspace", options: [] }];
    expect(render(empty, { status: "loading" })).toContain("Searching your workspace…");
    expect(render(empty, { status: "error" })).toContain("Search is unavailable right now");
    const none = render(empty, { status: "done", results: [] });
    expect(none).toContain("No matches in your workspace");
    expect(none).toContain(">0 results</p>");
    expect(render(empty, { status: "loading" })).toContain('aria-live="polite"></p>');
  });
});

function never(): never {
  throw new Error("unreachable");
}
