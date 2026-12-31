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

const kept = (draft: FormDraft = emptyDraft, handover?: { text?: string; bot?: string }) => ({ draft, handover, attempts: new Map(), lost: new Map() });
const render = (address = "/jobs/new") => renderToStaticMarkup(<MemoryRouter initialEntries={[address]}><NewJob /></MemoryRouter>);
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

it("fills from a button's handover, a link and the kept draft", () => {
  desk.memory = kept(emptyDraft, { text: "Scan the prices", bot: "fern" });
  expect(render()).toMatch(/<textarea[^>]*>Scan the prices<\/textarea>/);
  desk.memory = kept();
  const linked = render("/jobs/new?example=Weekly+GitHub+summary&bot=fern");
  expect(linked).toContain('value="Weekly GitHub summary"');
  expect(chosen(linked)).toEqual(["fern", "weekly"]);
  expect(render("/jobs/new?outcome=Review+the+queue&cadence=once")).toMatch(/<textarea[^>]*>Review the queue<\/textarea>/);
  desk.memory = kept({ text: "Half written", bot: "fern", when: "weekdays" });
  const back = render();
  expect(back).toContain("Half written");
  expect(chosen(back)).toEqual(["fern", "weekdays"]);
});

it.each(["cadence=hourly", "example=Gone", "schedule", "from=gone"])("opens /jobs/new?%s as a daily schedule", query => {
  expect(chosen(render(`/jobs/new?${query}`))).toEqual(["", "daily"]);
});

it("keeps a schedule's timing when nothing new arrives, written or not", () => {
  desk.memory = kept({ ...emptyDraft, when: "daily", time: "07:15" });
  const html = render();
  expect(chosen(html)).toEqual(["", "daily"]);
  expect(html).toContain('value="07:15"');
});

it("names an attached file on its closed section", () => {
  desk.memory = kept({ text: "x", bot: "", files: [{ name: "prices.csv", text: "a,b" }, { name: "b.txt", text: "B" }] });
  const html = render();
  expect(html).toContain("Name, files and links (prices.csv, b.txt attached)");
  expect(html).toContain("Remove prices.csv");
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

it("offers Clear only when the form holds something", () => {
  expect(render("/jobs/new?cadence=daily")).not.toContain(">Clear</button>");
  desk.memory = kept({ text: "", bot: "", title: "Left over" });
  expect(render()).toContain(">Clear</button>");
});
