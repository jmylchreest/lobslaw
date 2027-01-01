import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { matchPage } from "../../frame/page";
import { Hearth } from "../../frame/Hearth";
import type { PendingDecision } from "../../api";
import type { Snapshot } from "../../lib/model";
import type { Reads } from "../../lib/standing";
import { pages } from "../../pages";

const decisions = vi.hoisted(() => ({ prompts: [] as PendingDecision[], loaded: true, failed: false, check: async () => {} }));
vi.mock("../../features/pending-decisions", async original => ({ ...await original<typeof import("../../features/pending-decisions")>(), usePendingDecisions: () => decisions }));

const harness = vi.hoisted(() => ({ index: 0, values: [] as unknown[], phone: false, sessions: {} as object }));
vi.mock("../../frame/useSettled", () => ({ useSettled: () => true }));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useState: (initial: unknown) => {
    const index = harness.index++;
    return [index in harness.values ? harness.values[index] : typeof initial === "function" ? initial() : initial, vi.fn()];
  },
}));
vi.mock("../../components/ChatSessions", () => ({ useChatSessions: () => ({ sessions: harness.sessions, draft: () => {} }), useChatAsks: () => ({}), useChatReports: () => ({ reports: {}, attach: () => {} }) }));
vi.mock("../../frame/WorkspaceHeader", async original => ({ ...await original<typeof import("../../frame/WorkspaceHeader")>(), usePhoneLayout: () => harness.phone }));

beforeEach(() => vi.stubGlobal("localStorage", { getItem: () => null }));
afterEach(() => { harness.phone = false; harness.sessions = {}; vi.unstubAllGlobals(); });

const bots = [{ id: "bracken", display_name: "Bracken", enabled: true, is_coordinator: true, group_id: "ours" }, { id: "fern", display_name: "Fern", enabled: true, group_id: "ours" }];
const current = { workspace: true, hobs: true, approvals: true, activity: true };
const job = (id: string, task = "task-1") => ({ id, bot: "fern", team: "ours", state: "waiting", task, title: id, created: "2026-12-06T12:00:00Z" });

function render(path: string, fields: Partial<Snapshot> = {}, roster: unknown[] = bots, read: Reads = current, approvals: object[] = []) {
  const snapshot = { jobs: [], artifacts: [], deliveries: [], schedules: [], monitors: [], last: "", now: "", demo: false, prefs: { timezone: "UTC" }, ...fields };
  harness.index = 0;
  harness.values = [false, approvals, [], snapshot, roster, [{ id: "ours", name: "Hollow Lane workshop", is_default: true }], "user:james", "James", "", "", ""];
  harness.values[11] = read;
  return renderToStaticMarkup(<MemoryRouter initialEntries={[path]}><Hearth pages={pages} /></MemoryRouter>);
}
const main = (html: string) => html.match(/<main[^>]*>(.*?)<\/main>/s)![1];

it("never offers a one-click approve for a real request, on a desktop or a phone", () => {
  for (const phone of [false, true]) {
    harness.phone = phone;
    const home = main(render("/", { jobs: [job("scan"), job("odd", "sample"), job("bare", "")] as Snapshot["jobs"] }));
    expect(home).toContain(">Fern needs your approval</h2>");
    expect(home).toContain(">Review</");
    expect(home).not.toMatch(/>(Approve|Allow|Deny)/);
  }
});

it("answers the sample workshop's request in one click", () => {
  expect(main(render("/", { demo: true, jobs: [job("scan", "sample")] as Snapshot["jobs"] }))).toContain(">Approve once</button>");
});

it("sends you to the approvals list only when it holds every request", () => {
  const asks = (...ids: string[]) => Object.fromEntries(ids.map(id => [id, { ask: { id: `ask-${id}`, reason: "Which one?" } }]));
  const team = ["fern", "pip", "moss"].map(id => ({ ...bots[1], id }));
  const approval = (id: string) => ({ id, actor: "bot:fern", state: "TASK_APPROVAL_STATE_WAITING", revision: "1", createdAt: "2026-12-06T12:00:00Z", operation: { action: "tool:web_fetch", resource: id, summary: id } });
  const home = (sessions: object, approvals: object[]) => {
    harness.sessions = sessions;
    return main(render("/", {}, [bots[0], ...team], current, approvals));
  };
  expect(home({}, ["a", "b", "c"].map(approval))).toMatch(/href="\/approvals"[^>]*>See all 3 requests</);
  expect(home(asks("fern", "pip", "moss"), [])).toMatch(/<button[^>]*>See all 3 requests</);
  // Some of each: the approvals list would leave the questions out.
  expect(home(asks("fern", "pip"), ["a", "b"].map(approval))).toMatch(/<button[^>]*>See all 4 requests</);
});

it("shows two of many requests and links to all, or one at a time on a phone", () => {
  const jobs = ["a", "b", "c", "d", "e"].map(id => job(id)) as Snapshot["jobs"];
  const desk = main(render("/", { jobs }));
  expect(desk.match(/class="hb-request-card"/g)).toHaveLength(2);
  // Jobs without approval records aren't on the list, so Home shows them.
  expect(desk).toMatch(/<button[^>]*>See all 5 requests</);
  expect(desk).not.toContain(">Later</button>");
  harness.phone = true;
  const phone = main(render("/", { jobs }));
  expect(phone.match(/class="hb-request-card"/g)).toHaveLength(1);
  expect(phone).toContain(">Later</button>");
  expect(phone).toContain('aria-label="Message Bracken"');
});

it("starts a new workshop by offering three hobs", () => {
  const home = main(render("/", {}, []));
  expect(home).toContain(">The house is ready.</h1>");
  expect(home.match(/class="hb-starter-card"/g)).toHaveLength(3);
  expect(home).toContain("See all six");
});

it("reads a delivery with no file as its own page, and says when one is gone", () => {
  const deliveries = [{ id: "note", title: "Your morning brief", text: "Two things need you.", bot: "bracken", team: "ours", date: "2026-12-06T06:31:00Z", kind: "reminder", read: false, archived: false }];
  const note = main(render("/inbox/note", { deliveries } as Partial<Snapshot>));
  expect(note).toContain(">Your morning brief</h1>");
  expect(note).toContain("Two things need you.");
  expect(note).toContain("All files");
  expect(note).toContain(">Mark unread<".replace("unread", "read"));
  expect(note).toContain(">Archive<");
  const gone = main(render("/inbox/missing"));
  expect(gone).toContain("That delivery isn’t here.");
  expect(gone).toContain('href="/artifacts"');
});

it("has a page for every old Inbox address", () => {
  for (const [pathname, path] of [["/inbox", "/inbox"], ["/inbox/", "/inbox"], ["/inbox/abc", "/inbox/:deliveryId"], ["/inbox/a%20b", "/inbox/:deliveryId"]]) {
    expect(matchPage(pages, { pathname })?.page.path, pathname).toBe(path);
  }
});

const headline = (read: Reads, fields: Partial<Snapshot> = {}) => main(render("/", fields, bots, read)).match(/<h1[^>]*>(.*?)<\/h1>/)![1];

it("calls nothing clear while a read is unanswered or failed", () => {
  for (const source of ["workspace", "hobs", "approvals"] as const) {
    expect(headline({ ...current, [source]: false }), source).toBe("Not everything loaded.");
    expect(headline({ ...current, [source]: undefined }), source).toBe("Checking the house.");
  }
  const failed = main(render("/", {}, bots, { ...current, approvals: false, activity: false }));
  expect(failed).toContain("Some records did not load: task approvals, recent hob activity.");
  expect(failed).toContain("Couldn’t check what is running.");
  expect(failed).not.toContain("Nothing running.");
});

it("shows a server-held chat approval after a fresh page load, with Approve and Deny", () => {
  decisions.prompts = [{ id: "chat-approval", turn_id: "turn", reason: "This action needs your approval.", channel: "bot", session_id: "fern", delivery_failed: true }];
  try {
    for (const phone of [false, true]) {
      harness.phone = phone;
      const html = main(render("/"));
      expect(html).toContain("This action needs your approval.");
      expect(html).toMatch(/>Approve<\/button>/);
      expect(html).toMatch(/>Deny<\/button>/);
      expect(html).toContain("Telegram could not receive this approval.");
      expect(html).not.toContain("All clear");
    }
  } finally { decisions.prompts = []; }
});
