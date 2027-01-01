import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import type { Bot } from "../../api";
import { Files } from "./Files";

const desk = vi.hoisted(() => ({ bots: [] as Bot[] }));
vi.mock("../../frame/DeskProvider", () => ({ useDesk: () => ({
  bots: desk.bots, team: { id: "ours" }, state: { artifacts: [], deliveries: [
    { id: "note", title: "Note", text: "Bring the notebook", bot: "pip", team: "ours", date: "2026-12-30T10:00:00Z", kind: "update", read: false, archived: false },
    { id: "ping", title: "Reminder", text: "Hidden reminder", bot: "pip", team: "ours", date: "2026-12-30T11:00:00Z", kind: "reminder", read: false, archived: false },
  ] },
}) }));

it("uses the hob filter's full roster for the row icon and excludes reminders", () => {
  for (const count of [1, 2]) {
    desk.bots = [{ id: "pip", display_name: "Pip" }, { id: "fern", display_name: "Fern" }].slice(0, count) as Bot[];
    const html = renderToStaticMarkup(<MemoryRouter><Files /></MemoryRouter>);
    expect(html).toContain("Bring the notebook");
    expect(html).not.toContain("Hidden reminder");
    expect(html).not.toContain('href="/inbox/ping"');
    expect(html.includes('class="hb-file-card-icon"')).toBe(count === 1);
    expect(html.includes('class="hb-portrait')).toBe(count === 2);
  }
});
