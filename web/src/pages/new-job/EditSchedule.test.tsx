import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Routine } from "../../lib/model";
import { NewJob } from "./NewJob";

const fixture = vi.hoisted(() => ({
  schedules: [] as Routine[], values: [] as unknown[], refs: [] as { current: unknown }[], index: 0, refIndex: 0,
  effects: [] as (() => unknown)[], nodes: [] as { type: unknown; props: Record<string, any> }[],
  mutate: vi.fn(), navigate: vi.fn(), clear: vi.fn(), message: vi.fn(),
  memory: { draft: { text: "Unfinished new job", bot: "fern" }, attempts: new Map() },
}));
vi.mock("react", async original => {
  const actual = await original<typeof import("react")>();
  return { ...actual,
    useState: (initial: unknown) => {
      const index = fixture.index++;
      if (!(index in fixture.values)) fixture.values[index] = typeof initial === "function" ? initial() : initial;
      return [fixture.values[index], (value: unknown) => { fixture.values[index] = typeof value === "function" ? value(fixture.values[index]) : value; }];
    },
    useRef: (initial: unknown) => fixture.refs[fixture.refIndex++] ??= { current: initial },
    useEffect: (effect: () => unknown) => { fixture.effects.push(effect); },
  };
});
vi.mock("react/jsx-runtime", async original => {
  const actual = await original<typeof import("react/jsx-runtime")>();
  function capture(type: unknown, props: Record<string, unknown>, key?: string) {
    fixture.nodes.push({ type, props });
    return actual.jsx(type as never, props, key);
  }
  return { ...actual, jsx: capture, jsxs: capture };
});
vi.mock("react/jsx-dev-runtime", async original => {
  const actual = await original<typeof import("react/jsx-dev-runtime")>();
  const jsxDEV: typeof actual.jsxDEV = (type, props, key, isStaticChildren, source, self) => {
    fixture.nodes.push({ type, props: props as Record<string, any> });
    return actual.jsxDEV(type, props, key, isStaticChildren, source, self);
  };
  return { ...actual, jsxDEV };
});
vi.mock("react-router-dom", async original => ({ ...await original<typeof import("react-router-dom")>(), useNavigate: () => fixture.navigate }));
vi.mock("../../lib/openPage", () => ({ useOpenPage: () => () => true }));
vi.mock("../../frame/DeskProvider", () => ({ useDesk: () => ({
  state: { schedules: fixture.schedules, prefs: { timezone: "Pacific/Auckland" }, jobs: [], notes: { fern: "New job default" } },
  bots: [{ id: "fern", display_name: "Fern", enabled: true }, { id: "pip", display_name: "Pip", enabled: true }], team: { id: "team" },
  mutate: fixture.mutate, setMessage: fixture.message,
  jobForm: { memory: fixture.memory, sending: false, setSending: vi.fn(), round: 0, clear: fixture.clear },
}) }));

const schedule: Routine = { id: "saved/id", title: "Bins", outcome: "Put the bins out", bot: "fern", team: "team", context: "Keep the green bin", formats: ["md"], cadence: "custom", days: [1, 4], time: "9:00", timezone: "Europe/London", paused: true, next: "2027-01-04T09:00:00Z" };
function render(edit = "saved/id") {
  fixture.index = 0; fixture.refIndex = 0; fixture.nodes = []; fixture.effects = [];
  return renderToStaticMarkup(<MemoryRouter initialEntries={[`/jobs/new?edit=${encodeURIComponent(edit)}`]}><NewJob /></MemoryRouter>);
}
const button = (text: string) => fixture.nodes.find(node => node.type === "button" && node.props.children === text)?.props;
const field = (type: string, value: string) => fixture.nodes.find(node => node.type === type && node.props.value === value)!.props;
async function submit() {
  fixture.nodes.find(node => node.type === "form")!.props.onSubmit({ preventDefault: vi.fn() });
  await vi.waitFor(() => expect(fixture.message).toHaveBeenCalledWith("Schedule saved."));
}

beforeEach(() => {
  vi.clearAllMocks(); fixture.values = []; fixture.refs = []; fixture.schedules = [schedule];
  fixture.mutate.mockResolvedValue(undefined);
  vi.stubGlobal("document", { activeElement: null });
  vi.stubGlobal("window", { confirm: vi.fn().mockReturnValue(false) });
  vi.useFakeTimers();
});
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

it("prefills the schedule, keeps the address and saves an edit without touching the new-job draft", async () => {
  const html = render();
  for (const text of ["Edit schedule", "Bins", "Put the bins out", "Keep the green bin", 'value="09:00"', "Europe/London", "Save schedule", "Delete schedule"]) expect(html).toContain(text);
  expect(html).not.toContain('value="now"');
  expect(html).not.toContain("Unfinished new job");
  const cleanups = fixture.effects.map(effect => effect());
  expect(fixture.navigate).not.toHaveBeenCalled();
  await submit();
  expect(fixture.mutate).toHaveBeenCalledExactlyOnceWith("schedules/saved%2Fid", { action: "edit", title: "Bins", outcome: "Put the bins out", bot: "fern", team: "team", context: "Keep the green bin", formats: ["md"], cadence: "custom", days: [1, 4], time: "09:00", timezone: "Europe/London" });
  expect(fixture.navigate).toHaveBeenCalledWith("/schedules");
  expect(fixture.clear).not.toHaveBeenCalled();
  expect(fixture.memory.draft.text).toBe("Unfinished new job");
  cleanups.forEach(cleanup => { if (typeof cleanup === "function") cleanup(); });
});

it("sends changes to the job, hob, timing and time zone through the same form", async () => {
  render();
  const cleanups = fixture.effects.map(effect => effect());
  field("textarea", "Put the bins out").onChange({ target: { value: "Use the blue bin" } });
  render();
  field("input", "pip").onChange();
  render();
  field("input", "09:00").onChange({ target: { value: "10:30" } });
  render();
  field("select", "Europe/London").onChange({ target: { value: "Europe/Paris" } });
  render();
  field("input", "daily").onChange();
  render();
  await submit();
  expect(fixture.mutate).toHaveBeenCalledWith("schedules/saved%2Fid", expect.objectContaining({ action: "edit", outcome: "Use the blue bin", bot: "pip", cadence: "daily", time: "10:30", timezone: "Europe/Paris" }));
  expect(fixture.mutate.mock.calls[0][1]).not.toHaveProperty("days");
  cleanups.forEach(cleanup => { if (typeof cleanup === "function") cleanup(); });
});

it("deletes only after confirmation", async () => {
  render();
  expect(button("Delete schedule")).toBeDefined();
  await button("Delete schedule")!.onClick();
  expect(fixture.mutate).not.toHaveBeenCalled();
  vi.mocked(window.confirm).mockReturnValue(true);
  await button("Delete schedule")!.onClick();
  await vi.waitFor(() => expect(fixture.mutate).toHaveBeenCalledExactlyOnceWith("schedules/saved%2Fid", { action: "delete" }));
  expect(fixture.navigate).toHaveBeenCalledWith("/schedules");
});

it.each(["gone", ""])("explains an unavailable id (%s) and offers a way back", id => {
  const html = render(id);
  expect(html).toContain("This schedule is no longer available.");
  expect(html).toContain('href="/schedules"');
  expect(html).not.toContain("Save schedule");
});

it("treats a schedule outside the selected team as unavailable", () => {
  fixture.schedules = [{ ...schedule, team: "other" }];
  expect(render()).toContain("This schedule is no longer available.");
});

it("keeps an empty context and UTC when no time zone was saved", async () => {
  fixture.schedules = [{ ...schedule, context: "", timezone: "" }];
  expect(render()).toContain('<option value="UTC" selected="">');
  await submit();
  expect(fixture.mutate).toHaveBeenCalledWith(expect.any(String), expect.objectContaining({ context: "", timezone: "UTC" }));
});

it("shows a refused edit and stays on the editor", async () => {
  fixture.mutate.mockRejectedValue(new Error("This schedule is no longer available."));
  render();
  fixture.nodes.find(node => node.type === "form")!.props.onSubmit({ preventDefault: vi.fn() });
  await vi.waitFor(() => expect(render()).toContain("This schedule is no longer available."));
  expect(fixture.navigate).not.toHaveBeenCalled();
});


it("requires a choice when the saved hob is no longer on duty", () => {
  fixture.schedules = [{ ...schedule, bot: "gone" }];
  expect(render()).toContain("Choose a hob. The saved hob is no longer on duty.");
  expect(button("Save schedule")!.disabled).toBe(true);
  fixture.nodes.find(node => node.type === "form")!.props.onSubmit({ preventDefault: vi.fn() });
  expect(fixture.mutate).not.toHaveBeenCalled();
});
