import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api";
import { kept, type Kept } from "../../lib/kept";
import { Report } from "./Report";
import { noFollowUp, type FollowUp } from "../../lib/followUp";

const harness = vi.hoisted(() => ({
  search: "",
  actions: [] as (() => Promise<void>)[],
  forms: [] as { action?: unknown; onSubmit?: (event: { preventDefault: () => void }) => void }[],
  setters: [] as ReturnType<typeof vi.fn>[],
  pending: -1,
  values: [] as unknown[],
  stateIndex: 0,
  navigate: vi.fn(),
  mutate: vi.fn(),
  message: vi.fn(),
  form: undefined as unknown as Kept<FollowUp>,
  prefs: { timezone: "Europe/London", quietStart: "22:00", quietEnd: "07:00", sound: true },
  artifact: {
    id: "report/with?parts",
    title: "Report",
    bot: "fern",
    team: "team",
    approved: 1,
    shares: {},
    versions: [{ number: 1, text: "Report text", date: "2026-12-01", job: "job/one", files: [] }],
  },
}));

vi.mock("react", async (original) => ({
  ...(await original<typeof import("react")>()),
  useState: (initial: unknown) => {
    const index = harness.stateIndex++;
    const value = index in harness.values ? harness.values[index] : typeof initial === "function" ? initial() : initial;
    const setter = vi.fn();
    harness.setters.push(setter);
    return [value, setter];
  },
  useActionState: (action: () => Promise<void>, initial: unknown) => {
    const index = harness.actions.length;
    harness.actions.push(action);
    return [initial, action, harness.pending === index];
  },
}));
vi.mock("react/jsx-runtime", async (original) => {
  const actual = await original<typeof import("react/jsx-runtime")>();
  function capture(type: unknown, props: Record<string, unknown>, key?: string) {
    if (type === "form") harness.forms.push(props as (typeof harness.forms)[number]);
    return actual.jsx(type as never, props, key);
  }
  return { ...actual, jsx: capture, jsxs: capture };
});
vi.mock("react/jsx-dev-runtime", async (original) => {
  const actual = await original<typeof import("react/jsx-dev-runtime")>();
  const jsxDEV: typeof actual.jsxDEV = (type, props, key, isStaticChildren, source, self) => {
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
  useSearchParams: () => [new URLSearchParams(harness.search), vi.fn()],
}));
vi.mock("../../frame/DeskProvider", () => ({
  useDesk: () => ({
    state: {
      demo: true,
      prefs: harness.prefs,
      artifacts: [harness.artifact],
      deliveries: [],
      jobs: [],
      notes: {},
    },
    bots: [{ id: "fern", display_name: "Fern", enabled: true, group_id: "team" }],
    team: { id: "team" },
    user: "user:owner", userName: "Stephen",
    mutate: harness.mutate,
    reload: vi.fn(),
    keptFollowUp: () => harness.form,
    setMessage: harness.message,
    setDebug: vi.fn(),
  }),
}));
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
vi.mock("../../features/report-reading", () => ({ ReportReading: () => null, readReportSections: () => undefined }));

beforeEach(() => {
  harness.search = "";
  harness.form = kept(noFollowUp);
  vi.restoreAllMocks();
  harness.actions = [];
  harness.forms = [];
  harness.setters = [];
  harness.pending = -1;
  harness.values = [];
  harness.stateIndex = 0;
  harness.mutate.mockReset().mockResolvedValue({});
  harness.message.mockReset();
  harness.navigate.mockReset();
});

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
    // Sharing sits above the document, so its form is first.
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
      await expect(harness.actions[entry.action]()).resolves.toBeUndefined();
      expect(harness.message).not.toHaveBeenCalledWith(entry.message);
      expect(harness.navigate).not.toHaveBeenCalled();
      if (entry.errorIndex >= 0) expect(harness.setters[entry.errorIndex]).toHaveBeenCalledWith("Node did not answer");
      else expect(harness.message).toHaveBeenCalledWith("Node did not answer");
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
  harness.values[3] = " user:reviewer ";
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
  await harness.actions[0]();
  expect(harness.message).toHaveBeenCalledWith("Revision conflict");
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
