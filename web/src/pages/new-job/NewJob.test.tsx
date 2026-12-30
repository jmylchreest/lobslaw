import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, expect, it, vi } from "vitest";
import { emptyDraft, type FormDraft } from "../../hearth/newJobDraft";
import { NewJob } from "./NewJob";

const desk = vi.hoisted(() => ({ memory: undefined as unknown, sending: false }));
vi.mock("../../frame/DeskProvider", () => ({
  useDesk: () => ({
    state: { demo: true, prefs: { timezone: "Europe/London" }, jobs: [], notes: {} },
    bots: [{ id: "fern", display_name: "Fern", enabled: true, group_id: "team" }],
    team: { id: "team" }, mutate: vi.fn(), setMessage: vi.fn(),
    jobForm: { memory: desk.memory, sending: desk.sending, setSending: vi.fn(), round: 0, clear: vi.fn() },
  }),
}));

const kept = (draft: FormDraft = emptyDraft) => ({ draft, attempts: new Map(), read: new Set<string>() });
const render = (address = "/jobs/new", state?: unknown) => renderToStaticMarkup(
  <MemoryRouter initialEntries={[{ pathname: address.split("?")[0], search: address.split("?")[1] ?? "", state }]}><NewJob /></MemoryRouter>);
const chosen = (html: string) => [...html.matchAll(/<input type="radio" name="[^"]+"( checked="")? value="([^"]*)"/g)].filter(match => match[1]).map(match => match[2]);

beforeEach(() => { desk.memory = kept(); desk.sending = false; });

it("opens on Now with a PDF, and can't start with nothing written", () => {
  const html = render();
  expect(chosen(html)).toEqual(["", "now"]);
  expect(html).toContain('<span class="hb-pill-fixed">A note, always</span>');
  expect(html).toContain('<button type="button" aria-pressed="true">PDF</button>');
  expect(html).toMatch(/<button[^>]*type="submit"[^>]*disabled=""/);
  expect(html).toContain("Describe the job first.");
});

it("fills from a button's router state, a link and the kept draft", () => {
  expect(render("/jobs/new", { job: { text: "Scan the prices", bot: "fern" } })).toMatch(/<textarea[^>]*>Scan the prices<\/textarea>/);
  const linked = render("/jobs/new?example=Weekly+GitHub+summary&bot=fern");
  expect(linked).toContain('value="Weekly GitHub summary"');
  expect(chosen(linked)).toEqual(["fern", "weekly"]);
  expect(render("/jobs/new?outcome=Review+the+queue&cadence=once")).toMatch(/<textarea[^>]*>Review the queue<\/textarea>/);
  desk.memory = kept({ text: "Half written", bot: "fern", when: "weekdays" });
  const back = render();
  expect(back).toContain("Half written");
  expect(chosen(back)).toEqual(["fern", "weekdays"]);
});

it("reads each history entry once, so later edits stay", () => {
  const memory = kept({ text: "Edited since", bot: "" });
  memory.read.add("default");
  desk.memory = memory;
  expect(render("/jobs/new?outcome=Old+words")).toContain("Edited since");
});

it("names the zone and offers no empty one", () => {
  const html = render("/jobs/new?cadence=daily&outcome=x");
  expect(html).toContain("Europe/London time");
  expect(html).toContain('<option value="Europe/London" selected="">Europe/London</option>');
  expect(html).toContain("from Settings");
  expect(html).not.toContain('<option value="">');
});

it("keeps both buttons focusable while something is on its way", () => {
  desk.sending = true;
  const html = render("/jobs/new?cadence=daily&outcome=x");
  expect(html.match(/<button[^>]*aria-disabled="true"/g)).toHaveLength(2);
});
