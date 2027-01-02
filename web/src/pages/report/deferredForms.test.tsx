import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api";
import { kept, type Kept } from "../../lib/kept";
import { Report } from "./Report";
import { Beside } from "../../frame/beside";
import { noFollowUp, type FollowUp } from "../../lib/followUp";

const harness = vi.hoisted(() => ({
  search: "",
  phone: false,
  draft: vi.fn(),
  elements: [] as Record<string, any>[],
  effects: [] as { effect: () => void; deps: unknown[] }[],
  deliveries: [] as import("../../lib/model").Delivery[],
  actionValues: [] as unknown[],
  actions: [] as (() => Promise<unknown>)[],
  forms: [] as { action?: unknown; onSubmit?: (event: { preventDefault: () => void }) => void }[],
  setters: [] as ReturnType<typeof vi.fn>[],
  pending: -1,
  values: [] as unknown[],
  stateIndex: 0,
  navigate: vi.fn(),
  mutate: vi.fn(),
  message: vi.fn(),
  close: vi.fn(),
  form: undefined as unknown as Kept<FollowUp>,
  prefs: { timezone: "Europe/London", quietStart: "22:00", quietEnd: "07:00", sound: true },
  artifact: {
    id: "report/with?parts",
    title: "Report",
    bot: "fern",
    team: "team",
    approved: 1,
    shares: {},
    versions: [{ number: 1, text: "Report text", date: "2026-12-01", job: "job/one", files: [{ name: "report.md", format: "md", size: 20 }] }],
  },
}));

vi.mock("react", async (original) => ({
  ...(await original<typeof import("react")>()),
  useEffect: (effect: () => void, deps: unknown[]) => { harness.effects.push({ effect, deps }); },
  useTransition: () => [false, (action: () => void) => action()],
  useState: (initial: unknown) => {
    const index = harness.stateIndex++;
    const value = index in harness.values ? harness.values[index] : typeof initial === "function" ? initial() : initial;
    const setter = vi.fn(value => { harness.values[index] = value; });
    harness.setters.push(setter);
    return [value, setter];
  },
  useActionState: (action: () => Promise<unknown>, initial: unknown) => {
    const index = harness.actions.length;
    const dispatch = async () => {
      const result = await action();
      harness.actionValues[index] = result;
      return result;
    };
    harness.actions.push(dispatch);
    return [harness.actionValues[index] ?? initial, dispatch, harness.pending === index];
  },
}));
vi.mock("react/jsx-runtime", async (original) => {
  const actual = await original<typeof import("react/jsx-runtime")>();
  function capture(type: unknown, props: Record<string, unknown>, key?: string) {
    harness.elements.push(props);
    if (type === "form") harness.forms.push(props as (typeof harness.forms)[number]);
    return actual.jsx(type as never, props, key);
  }
  return { ...actual, jsx: capture, jsxs: capture };
});
vi.mock("react/jsx-dev-runtime", async (original) => {
  const actual = await original<typeof import("react/jsx-dev-runtime")>();
  const jsxDEV: typeof actual.jsxDEV = (type, props, key, isStaticChildren, source, self) => {
    harness.elements.push(props as Record<string, any>);
    if (type === "form") harness.forms.push(props as (typeof harness.forms)[number]);
    return actual.jsxDEV(type, props, key, isStaticChildren, source, self);
  };
  return { ...actual, jsxDEV };
});
vi.mock("react-router-dom", () => ({
  Link: ({ to, children, ...props }: { to: string; children: React.ReactNode }) => (
    <a href={to} {...props}>
      {children}
    </a>
  ),
  useNavigate: () => harness.navigate,
  useLocation: () => ({ state: undefined }),
  useParams: () => ({ artifactId: harness.artifact.id }),
  useSearchParams: () => [new URLSearchParams(harness.search), (params: URLSearchParams) => { harness.search = params.toString(); }],
}));
vi.mock("../../frame/DeskProvider", () => ({
  useDesk: () => ({
    state: {
      demo: true,
      prefs: harness.prefs,
      artifacts: [harness.artifact],
      deliveries: harness.deliveries,
      jobs: [],
      notes: {},
    },
    bots: [{ id: "fern", display_name: "Fern", enabled: true, group_id: "team" },
      { id: "cedar", display_name: "Cedar", enabled: true, group_id: "team" },
      { id: "ash", display_name: "Ash", enabled: false, group_id: "team" }],
    team: { id: "team" },
    user: "user:owner", userName: "Stephen",
    mutate: harness.mutate,
    reload: vi.fn(),
    keptFollowUp: () => harness.form,
    setMessage: harness.message,
    setDebug: vi.fn(),
  }),
}));
vi.mock("../../components/ChatSessions", () => ({ useChatSessions: () => ({ draft: harness.draft }) }));
vi.mock("../../frame/WorkspaceHeader", () => ({ usePhoneLayout: () => harness.phone }));
vi.mock("../../lib/openPage", () => ({ useOpenPage: () => () => true }));
vi.mock("../../ui/button", () => ({
  Button: ({ children, onClick }: { children: React.ReactNode; onClick: () => void }) => (
    <button type="button" onClick={onClick}>
      {children}
    </button>
  ),
}));
vi.mock("../../frame/Hearth", () => ({
  botName: () => "Fern",
  Portrait: () => null,
}));
vi.mock("../../features/report-reading", () => ({ ReportReading: ({ text }: { text: string }) => <p>{text}</p>, readReportSections: () => undefined }));

beforeEach(() => {
  harness.search = "";
  harness.phone = false;
  harness.elements = [];
  harness.effects = [];
  harness.deliveries = [];
  harness.actionValues = [];
  harness.draft.mockReset();
  harness.artifact.approved = 1;
  harness.artifact.versions = harness.artifact.versions.slice(0, 1);
  harness.form = kept(noFollowUp);
  vi.restoreAllMocks();
  harness.actions = [];
  harness.forms = [];
  harness.setters = [];
  harness.pending = -1;
  harness.values = [];
  harness.values[3] = true;
  harness.close.mockReset();
  vi.stubGlobal("document", { querySelector: () => ({ close: harness.close }) });
  harness.stateIndex = 0;
  harness.mutate.mockReset().mockResolvedValue({});
  harness.message.mockReset();
  harness.navigate.mockReset();
});

afterEach(() => vi.unstubAllGlobals());

const cases = [
  {
    name: "artifact follow-up",
    Component: Report,
    action: 0,
    path: "artifacts/report%2Fwith%3Fparts",
    errorIndex: -1,
    payload: { action: "revise", expected: 1, version: 1, text: "", bot: "" },
    label: "Ask for changes",
    message: "Revision queued. It will appear in Files.",
  },
  {
    name: "artifact share",
    Component: Report,
    search: "section=share",
    action: 1,
    // The sharing panel precedes the modal in document order.
    form: 0,
    path: "artifacts/report%2Fwith%3Fparts",
    errorIndex: -1,
    payload: { action: "share", expected: 1, version: 1, account: "user:" },
    label: "Give access",
    message: "Access granted. Send them the link.",
  },
];

for (const entry of cases) {
  const formIndex = "form" in entry ? entry.form! : entry.action;
  describe(entry.name, () => {
    beforeEach(() => {
      if ("search" in entry) harness.search = entry.search!;
    });

    it("uses a form action and preserves the payload and success message", async () => {
      renderToStaticMarkup(<entry.Component />);
      expect(harness.forms[formIndex].action).toBe(harness.actions[entry.action]);
      await harness.actions[entry.action]();
      expect(harness.mutate).toHaveBeenCalledExactlyOnceWith(entry.path, entry.payload, expect.any(AbortSignal));
      expect(harness.message).toHaveBeenCalledWith(entry.message);
    });

    it("keeps the original error and permits a retry without navigating on failure", async () => {
      harness.mutate.mockRejectedValueOnce(new ApiError(409, "Node did not answer"));
      renderToStaticMarkup(<entry.Component />);
      const result = await harness.actions[entry.action]();
      if (entry.action === 0) expect(result).toMatchObject({ said: "Node did not answer" });
      else expect(result).toBeUndefined();
      expect(harness.message).not.toHaveBeenCalledWith(entry.message);
      expect(harness.navigate).not.toHaveBeenCalled();
      if (entry.errorIndex >= 0) expect(harness.setters[entry.errorIndex]).toHaveBeenCalledWith("Node did not answer");
      else if (entry.action !== 0) expect(harness.message).toHaveBeenCalledWith("Node did not answer");
      await harness.actions[entry.action]();
      expect(harness.message).toHaveBeenCalledWith(entry.message);
    });

    it("keeps the exact submit label and disables it while pending", () => {
      harness.pending = entry.action;
      const html = renderToStaticMarkup(<entry.Component />);
      expect(html).toMatch(new RegExp(`<button[^>]*disabled=""[^>]*aria-busy="true"[^>]*>${entry.label}</button>`));
    });

    it("blocks a second submit before React renders pending", async () => {
      renderToStaticMarkup(<entry.Component />);
      const preventDefault = vi.fn();
      const begin = harness.forms[formIndex].onSubmit!;
      begin({ preventDefault });
      expect(preventDefault).not.toHaveBeenCalled();
      begin({ preventDefault });
      expect(preventDefault).toHaveBeenCalledOnce();
      await harness.actions[entry.action]();
      begin({ preventDefault });
      expect(preventDefault).toHaveBeenCalledOnce();
    });
  });
}

it("keeps handoff text and recipient in the selected artifact version", async () => {
  harness.form.set(now => ({ ...now, text: "Check the totals", target: "cedar" }));
  renderToStaticMarkup(<Report />);
  await harness.actions[0]();
  expect(harness.mutate).toHaveBeenCalledExactlyOnceWith("artifacts/report%2Fwith%3Fparts", {
    action: "handoff",
    expected: 1,
    version: 1,
    text: "Check the totals",
    bot: "cedar",
  }, expect.any(AbortSignal));
  expect(harness.message).toHaveBeenCalledWith("Handoff queued.");
  expect(harness.form.get()).toMatchObject({ text: "", attempts: {} });
});

it("won't send again while a form left earlier is still sending", () => {
  harness.form.set(now => ({ ...now, sending: true }));
  renderToStaticMarkup(<Report />);
  const preventDefault = vi.fn();
  harness.forms[0].onSubmit!({ preventDefault });
  expect(preventDefault).toHaveBeenCalledOnce();
});

it("normalises the sharing account without clearing the follow-up draft", async () => {
  harness.search = "section=share";
  harness.form.set(now => ({ ...now, text: "Keep this draft" }));
  harness.values[4] = " user:reviewer ";
  renderToStaticMarkup(<Report />);
  await harness.actions[1]();
  expect(harness.mutate).toHaveBeenCalledExactlyOnceWith("artifacts/report%2Fwith%3Fparts", {
    action: "share",
    expected: 1,
    version: 1,
    account: "user:reviewer",
  }, expect.any(AbortSignal));
  expect(harness.form.get().text).toBe("Keep this draft");
});

it("locks both artifact forms together and releases them after a failed save", async () => {
  harness.search = "section=share";
  harness.mutate.mockRejectedValueOnce(new ApiError(409, "Revision conflict"));
  renderToStaticMarkup(<Report />);
  const preventDefault = vi.fn();
  harness.forms[0].onSubmit!({ preventDefault });
  harness.forms[1].onSubmit!({ preventDefault });
  expect(preventDefault).toHaveBeenCalledOnce();
  expect(await harness.actions[0]()).toMatchObject({ said: "Revision conflict" });
  harness.forms[0].onSubmit!({ preventDefault });
  expect(preventDefault).toHaveBeenCalledOnce();
  await harness.actions[1]();
  expect(harness.message).toHaveBeenLastCalledWith("Access granted. Send them the link.");
});

it("names the reader and tidies other report recipients' ids", () => {
  harness.search = "section=share";
  harness.artifact.shares = { "user:owner": 1, "user:8805536611": 1 };
  vi.stubGlobal("window", { location: { origin: "https://example.test" } });
  try {
    const html = renderToStaticMarkup(<Report />);
    expect(html).toContain("Stephen");
    expect(html).toContain("8805536611");
    expect(html).not.toMatch(/user:/);
  } finally { harness.artifact.shares = {}; vi.unstubAllGlobals(); }
});

it("closes the sheet only after a successful follow-up", async () => {
  harness.form.set(now => ({ ...now, text: "Check the totals" }));
  harness.mutate.mockRejectedValueOnce(new ApiError(409, "Try again"));
  renderToStaticMarkup(<Report />);
  expect(await harness.actions[0]()).toMatchObject({ said: "Try again" });
  expect(harness.close).not.toHaveBeenCalled();
  await harness.actions[0]();
  expect(harness.close).toHaveBeenCalledOnce();
});

function page(beside?: React.ContextType<typeof Beside>) {
  harness.stateIndex = 0;
  harness.elements = [];
  harness.forms = [];
  harness.actions = [];
  return renderToStaticMarkup(<Beside value={beside}><Report /></Beside>);
}
const element = (predicate: (props: Record<string, any>) => boolean) => harness.elements.find(predicate)!;

it("makes the report the page and opens the sheet only from Change report", () => {
  harness.values[3] = false;
  const html = page();
  expect(html).toContain("Report text");
  expect(html).not.toContain("<textarea");
  expect(html).not.toContain("<form");
  expect(html).not.toContain("<dialog");
  element(p => p.id === "hb-followup-open").onClick();
  expect(page()).toContain("<dialog");
  expect(page()).toContain("Change this report");
});

it("returns focus to Change report on closing the sheet and preserves its draft", () => {
  harness.form.set(now => ({ ...now, text: "Keep this draft" }));
  page();
  const focus = vi.fn();
  element(p => p.id === "hb-followup-open").ref.current = { focus };
  element(p => p.className === "hb-change-request").onClose();
  expect(focus).toHaveBeenCalledWith({ preventScroll: true });
  expect(page()).not.toContain("<dialog");
  expect(harness.form.get().text).toBe("Keep this draft");
});

it("keeps errors in the sheet after a refused Change it submission", async () => {
  harness.form.set(now => ({ ...now, text: "Check the totals" }));
  harness.mutate.mockRejectedValueOnce(new ApiError(409, "Please try again"));
  page();
  await harness.actions[0]();
  expect(page()).toContain("Please try again");
  expect(harness.close).not.toHaveBeenCalled();
});

it("keeps desktop actions beside the report, with comparison and sharing available", () => {
  harness.values[3] = false;
  harness.artifact.versions.push({ ...harness.artifact.versions[0], number: 2 });
  const html = page();
  expect(html.indexOf("Report text")).toBeLessThan(html.indexOf("hb-report-actions"));
  expect(html).toContain("Download report (.md)");
  for (const label of ["Change report", "Keep it", "Share", "Compare"]) {
    expect(element(p => p.children === label)).toBeDefined();
  }
  element(p => p.children === "Share").onClick();
  expect(page()).toContain('id="hb-share"');
  element(p => p.children === "Compare").onClick();
  expect(page()).toContain("Close comparison");
});

it("offers two phone bar actions and keeps the other actions in More", () => {
  harness.phone = true;
  harness.values[3] = false;
  harness.artifact.versions.push({ ...harness.artifact.versions[0], number: 2 });
  const html = page();
  expect(html).toMatch(/hb-readpage-bar.*?Download .md.*?Change report/s);
  expect(html).not.toContain("hb-report-actions");
  const items = element(p => p.label === "More actions").items;
  expect(items.map((item: { label: string }) => item.label)).toEqual(expect.arrayContaining(["Keep it", "Share", "Compare", "Ask Fern", "Ask for changes"]));
  items.find((item: { label: string }) => item.label === "Share").onSelect();
  expect(page()).toContain('id="hb-share"');
});

it.each([false, true])("takes the existing ask path with a composer draft (beside: %s)", beside => {
  const ask = vi.fn();
  const panel = beside ? { ask, putBack: vi.fn(), lend: () => () => {} } : undefined;
  page(panel);
  element(p => p.hob === "Fern").onAsk("Why these totals?");
  expect(harness.draft).toHaveBeenCalledWith("fern", "Why these totals?");
  if (beside) expect(ask).toHaveBeenCalledWith("fern", { id: harness.artifact.id, version: 1 });
  else expect(harness.navigate).toHaveBeenCalledWith("/bots/fern?report=report%2Fwith%3Fparts&version=1");
  expect(harness.mutate).not.toHaveBeenCalled();
});

it("opens the sheet from the existing followup deep link", () => {
  harness.values[3] = false;
  harness.search = "section=followup";
  page();
  const click = element(p => p.id === "hb-followup-open").onClick;
  vi.stubGlobal("document", { getElementById: () => ({ click }) });
  harness.effects.find(e => e.deps[0] === "followup")!.effect();
  expect(page()).toContain("<dialog");
});

it("submits Change it with the target chosen from the enabled hob chips", async () => {
  harness.form.set(now => ({ ...now, text: "Check the totals" }));
  page();
  const others = element(p => p.hob === "Fern").others;
  expect(others).toEqual([{ id: "cedar", name: "Cedar" }]);
  element(p => p.type === "radio" && p.value === "cedar").onChange();
  expect(page()).toContain(">Hand off</button>");
  await harness.actions[0]();
  expect(harness.mutate).toHaveBeenCalledWith("artifacts/report%2Fwith%3Fparts", {
    action: "handoff", expected: 1, version: 1, text: "Check the totals", bot: "cedar",
  }, expect.any(AbortSignal));
});

it.each([false, true])("keeps the version from its desktop or phone action (phone: %s)", async phone => {
  harness.phone = phone;
  harness.values[3] = false;
  harness.artifact.approved = 0;
  page();
  if (phone) element(p => p.label === "More actions").items.find((item: { label: string }) => item.label === "Keep it").onSelect();
  else element(p => p.children === "Keep it").onClick();
  expect(harness.mutate).toHaveBeenCalledWith("artifacts/report%2Fwith%3Fparts", {
    action: "approve", expected: 0, version: 1,
  }, expect.any(AbortSignal));
});

it("keeps the delivery actions in More", () => {
  harness.deliveries = [{ id: "entry", artifact: harness.artifact.id, version: 1, bot: "fern", team: "team", title: "Report", kind: "result", text: "", date: "2026-12-01", read: true, archived: true }];
  page();
  expect(element(p => p.label === "More actions").items.map((item: { label: string }) => item.label)).toEqual(expect.arrayContaining(["Mark unread", "Restore"]));
});
