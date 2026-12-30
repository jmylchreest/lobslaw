import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { GiveJob, MonitorForm, Schedules, Settings } from "./forms";
import { Report } from "../pages/report/Report";
import { api } from "../api";
import { hearthApi } from "./model";

const harness = vi.hoisted(() => ({
  search: "outcome=Review+the+queue&bot=fern",
  carried: undefined as unknown,
  actions: [] as (() => Promise<void>)[],
  forms: [] as { action?: unknown; onSubmit?: (event: { preventDefault: () => void }) => void }[],
  buttons: [] as { children?: unknown; onClick?: () => void }[],
  tasks: [] as Promise<void>[],
  setters: [] as ReturnType<typeof vi.fn>[],
  pending: -1,
  previewPending: false,
  demo: true,
  values: [] as unknown[],
  stateIndex: 0,
  navigate: vi.fn(),
  mutate: vi.fn(),
  message: vi.fn(),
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
  useTransition: () => [harness.previewPending, (action: () => Promise<void>) => harness.tasks.push(action())],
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
    if (type === "button") harness.buttons.push(props as (typeof harness.buttons)[number]);
    return actual.jsx(type as never, props, key);
  }
  return { ...actual, jsx: capture, jsxs: capture };
});
vi.mock("react/jsx-dev-runtime", async (original) => {
  const actual = await original<typeof import("react/jsx-dev-runtime")>();
  const jsxDEV: typeof actual.jsxDEV = (type, props, key, isStaticChildren, source, self) => {
    if (type === "form") harness.forms.push(props as (typeof harness.forms)[number]);
    if (type === "button") harness.buttons.push(props as (typeof harness.buttons)[number]);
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
  useLocation: () => ({ state: harness.carried }),
  useParams: () => ({ artifactId: harness.artifact.id }),
  useSearchParams: () => [new URLSearchParams(harness.search), vi.fn()],
}));
vi.mock("../frame/DeskProvider", () => ({
  useDesk: () => ({
    state: {
      demo: harness.demo,
      prefs: harness.prefs,
      artifacts: [harness.artifact],
      deliveries: [],
      jobs: [],
      notes: {},
    },
    bots: [{ id: "fern", display_name: "Fern", enabled: true, group_id: "team" }],
    team: { id: "team" },
    user: "user:owner",
    mutate: harness.mutate,
    setMessage: harness.message,
    setDebug: vi.fn(),
    setShowDailyBrief: vi.fn(),
  }),
}));
vi.mock("../ui/button", () => ({
  Button: ({ children, onClick }: { children: React.ReactNode; onClick: () => void }) => (
    <button type="button" onClick={onClick}>
      {children}
    </button>
  ),
}));
vi.mock("../lib/chime", () => ({ chime: vi.fn() }));
vi.mock("./Hearth", () => ({
  botName: () => "Fern",
  Portrait: () => null,
}));
vi.mock("../components/Pwa", () => ({ InstallApp: () => null }));
vi.mock("../components/PushControls", () => ({ PushControls: () => null }));
vi.mock("./GitHubPanel", () => ({ GitHubPanel: () => null }));
vi.mock("./ReportReading", () => ({ ReportReading: () => null, readReportSections: () => undefined }));

beforeEach(() => {
  harness.search = "outcome=Review+the+queue&bot=fern";
  harness.carried = undefined;
  vi.restoreAllMocks();
  harness.actions = [];
  harness.forms = [];
  harness.buttons = [];
  harness.tasks = [];
  harness.setters = [];
  harness.pending = -1;
  harness.previewPending = false;
  harness.demo = true;
  harness.values = [];
  harness.stateIndex = 0;
  harness.mutate.mockReset().mockResolvedValue({});
  harness.message.mockReset();
  harness.navigate.mockReset();
});

const cases = [
  {
    name: "recurring schedule",
    Component: GiveJob,
    action: 0,
    path: "schedules",
    errorIndex: 9,
    payload: {
      title: "Review the queue",
      outcome: "Review the queue",
      bot: "fern",
      team: "team",
      context: "",
      formats: ["pdf"],
      cadence: "daily",
      time: "06:30",
      timezone: "Europe/London",
    },
    label: "Saving…",
    message: "Schedule saved.",
  },
  {
    name: "standing brief",
    Component: MonitorForm,
    action: 0,
    path: "monitors",
    errorIndex: 2,
    payload: {
      name: "",
      bot: "fern",
      url: "",
      header: "Authorization",
      protocol: "",
      readAction: "",
      fixAction: "",
      investigation: "",
      identifier: "",
      field: "status",
      match: "",
      key: "",
      fixUrl: "",
      fixBody: "",
      interval: 15,
      consent: false,
      team: "team",
    },
    label: "Save standing brief",
    message: "Monitor saved. The Hearth will check it in the background.",
  },
  {
    name: "preferences",
    Component: Settings,
    action: 0,
    path: "settings",
    errorIndex: -1,
    payload: harness.prefs,
    label: "Save preferences",
    message: "Preferences saved.",
  },
  {
    name: "artifact follow-up",
    Component: Report,
    action: 0,
    path: "artifacts/report%2Fwith%3Fparts",
    errorIndex: -1,
    payload: { action: "revise", expected: 1, version: 1, text: "", bot: "" },
    label: "Ask for changes",
    message: "Revision queued. It will appear in your Inbox.",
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
      expect(harness.mutate).toHaveBeenCalledExactlyOnceWith(entry.path, entry.payload);
      expect(harness.message).toHaveBeenCalledWith(entry.message);
      if (entry.path === "schedules" || entry.path === "monitors")
        expect(harness.navigate).toHaveBeenCalledWith("/schedules");
    });

    it("keeps the original error and permits a retry without navigating on failure", async () => {
      harness.mutate.mockRejectedValueOnce(new Error("Node did not answer"));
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

const previews = [
  {
    Component: GiveJob,
    label: "Preview first run",
    path: "preview-schedule",
    result: { next: "2026-12-06T06:30:00Z", runs: ["2026-12-06T06:30:00Z", "2026-12-07T06:30:00Z"] },
    valueIndex: 8,
    errorIndex: 9,
  },
  {
    Component: MonitorForm,
    label: "Test read-only check",
    path: "test-monitor",
    result: { value: "healthy" },
    valueIndex: 3,
    errorIndex: 2,
  },
];

for (const { Component, label, path, result, valueIndex, errorIndex } of previews) {
  describe(label, () => {
    it("uses its own action, blocks duplicate clicks and keeps the submit locked", async () => {
      const post = vi.spyOn(hearthApi, "post").mockResolvedValue(result);
      renderToStaticMarkup(<Component />);
      const preview = harness.buttons.find((button) => button.children === label)!;
      preview.onClick!();
      preview.onClick!();
      const preventDefault = vi.fn();
      harness.forms[0].onSubmit!({ preventDefault });
      expect(preventDefault).toHaveBeenCalledOnce();
      await Promise.all(harness.tasks);
      expect(post).toHaveBeenCalledOnce();
      expect(post.mock.calls[0][0]).toBe(path);
      expect(post.mock.calls[0][1]).toEqual(cases[Component === GiveJob ? 0 : 1].payload);
      expect(harness.setters[valueIndex]).toHaveBeenCalledWith(
        expect.stringMatching(/^(First run:|Read-only check succeeded: healthy)/),
      );
      expect(harness.mutate).not.toHaveBeenCalled();
      expect(harness.navigate).not.toHaveBeenCalled();
    });

    it("shows a preview failure and releases the shared lock", async () => {
      vi.spyOn(hearthApi, "post").mockRejectedValue(new Error("Read denied"));
      renderToStaticMarkup(<Component />);
      harness.buttons.find((button) => button.children === label)!.onClick!();
      await Promise.all(harness.tasks);
      expect(harness.setters[errorIndex]).toHaveBeenCalledWith("Read denied");
      const preventDefault = vi.fn();
      harness.forms[0].onSubmit!({ preventDefault });
      expect(preventDefault).not.toHaveBeenCalled();
    });

    it("does not give the save button a preview pending label", () => {
      harness.previewPending = true;
      const html = renderToStaticMarkup(<Component />);
      expect(html).toMatch(new RegExp(`<button[^>]*disabled=""[^>]*aria-busy="true"[^>]*>${label}</button>`));
      expect(html).not.toContain("Saving…");
    });
  });
}

it("keeps handoff text and recipient in the selected artifact version", async () => {
  harness.values[0] = "Check the totals";
  harness.values[2] = "cedar";
  renderToStaticMarkup(<Report />);
  await harness.actions[0]();
  expect(harness.mutate).toHaveBeenCalledExactlyOnceWith("artifacts/report%2Fwith%3Fparts", {
    action: "handoff",
    expected: 1,
    version: 1,
    text: "Check the totals",
    bot: "cedar",
  });
  expect(harness.message).toHaveBeenCalledWith("Handoff queued.");
  const clear = harness.setters[0].mock.calls[0][0] as (now: string) => string;
  expect([clear("Check the totals"), clear("Typed since")]).toEqual(["", "Typed since"]);
});

it("normalises the sharing account without clearing the follow-up draft", async () => {
  harness.search = "section=share";
  harness.values[0] = "Keep this draft";
  harness.values[1] = " user:reviewer ";
  renderToStaticMarkup(<Report />);
  await harness.actions[1]();
  expect(harness.mutate).toHaveBeenCalledExactlyOnceWith("artifacts/report%2Fwith%3Fparts", {
    action: "share",
    expected: 1,
    version: 1,
    account: "user:reviewer",
  });
  expect(harness.setters[0]).not.toHaveBeenCalled();
});

it("keeps the exact consented monitor fix in the save and read-only test payloads", async () => {
  const fields = {
    ...cases[1].payload,
    name: "Source watch",
    url: "https://example.test/status",
    key: "test-only-token",
    fixUrl: "https://example.test/reset",
    fixBody: '{"reset":true}',
    consent: true,
  };
  harness.values[0] = fields;
  harness.values[1] = true;
  const post = vi.spyOn(hearthApi, "post").mockResolvedValue({ value: "healthy" });
  renderToStaticMarkup(<MonitorForm />);
  harness.buttons.find((button) => button.children === "Test read-only check")!.onClick!();
  await Promise.all(harness.tasks);
  expect(post).toHaveBeenCalledExactlyOnceWith("test-monitor", fields);
  await harness.actions[0]();
  expect(harness.mutate).toHaveBeenCalledExactlyOnceWith("monitors", fields);
});

it("locks both artifact forms together and releases them after a failed save", async () => {
  harness.search = "section=share";
  harness.mutate.mockRejectedValueOnce(new Error("Revision conflict"));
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

it.each([
  { Component: GiveJob, errorIndex: 9 },
  { Component: MonitorForm, errorIndex: 2 },
])("renders server errors as text in $Component.name", ({ Component, errorIndex }) => {
  harness.values[errorIndex] = '<img src="x" onerror="alert(1)">';
  const html = renderToStaticMarkup(<Component />);
  expect(html).toContain("&lt;img");
  expect(html).not.toContain('<img src="x"');
});

describe("schedule builder", () => {
  const timingIndex = 5;
  const zonePickerIndex = 6;
  const job = { title: "Review the queue", outcome: "Review the queue", bot: "fern", team: "team", context: "", formats: ["pdf"] };

  it.each([
    [{ cadence: "once", time: "09:00", date: "2026-12-24", days: [1], zone: "Asia/Tokyo" }, { cadence: "once", time: "09:00", date: "2026-12-24", timezone: "Asia/Tokyo" }],
    [{ cadence: "custom", time: "07:15", date: "2026-12-24", days: [5, 1], zone: "Europe/London" }, { cadence: "custom", time: "07:15", days: [1, 5], timezone: "Europe/London" }],
    [{ cadence: "weekly", time: "06:30", date: "2026-12-24", days: [2], zone: "Europe/London" }, { cadence: "weekly", time: "06:30", timezone: "Europe/London" }],
  ])("saves %o as its own request body", async (timing, body) => {
    harness.values[timingIndex] = timing;
    renderToStaticMarkup(<GiveJob />);
    await harness.actions[0]();
    expect(harness.mutate).toHaveBeenCalledExactlyOnceWith("schedules", { ...job, ...body });
  });

  it("will not save a custom schedule with no days", async () => {
    harness.values[timingIndex] = { cadence: "custom", time: "07:00", date: "", days: [], zone: "Europe/London" };
    renderToStaticMarkup(<GiveJob />);
    const preventDefault = vi.fn();
    harness.forms[0].onSubmit!({ preventDefault });
    expect(preventDefault).toHaveBeenCalledOnce();
    expect(harness.setters[9]).toHaveBeenCalledWith("Choose at least one day.");
  });

  it("starts with a PDF alongside the Inbox note, marked with a check", () => {
    const html = renderToStaticMarkup(<GiveJob />);
    expect(html).toMatch(/<button type="button" class="hb-sb-option mono" aria-pressed="true"><svg[^>]*>.*?<\/svg>PDF<\/button>/);
    expect(html).toContain('<button type="button" class="hb-sb-option mono" aria-pressed="false">CSV</button>');
    expect(html).toContain('<span class="hb-sb-always">Inbox note, always</span>');
  });

  it("opens with Once chosen when New job is scheduled for later, and with Daily otherwise", () => {
    const chosen = (html: string) => [...html.matchAll(/<input type="radio" name="cadence"( checked="")? value="([a-z]+)"/g)].filter(match => match[1]).map(match => match[2]);
    harness.search = "cadence=once";
    const once = renderToStaticMarkup(<GiveJob />);
    expect(chosen(once)).toEqual(["once"]);
    expect(once).toMatch(/<label class="hb-sb-option"><input type="radio" name="cadence" checked="" value="once"\/><svg[^>]*>.*?<\/svg>Once<\/label>/);
    expect(once).toContain('id="hb-date"');
    for (const search of ["", "cadence=hourly"]) {
      harness.search = search;
      expect(chosen(renderToStaticMarkup(<GiveJob />)), search).toEqual(["daily"]);
    }
  });

  it("starts from the job New job carried over", () => {
    harness.search = "cadence=once";
    harness.carried = { job: { text: "Scan the prices", bot: "fern" } };
    const html = renderToStaticMarkup(<GiveJob />);
    expect(html).toMatch(/<textarea id="hb-outcome"[^>]*>Scan the prices<\/textarea>/);
    expect(html).toContain('<input type="radio" name="hob" checked="" value="fern"/>');
  });

  it("disables preview and save while the timing is incomplete, and says why", () => {
    harness.values[timingIndex] = { cadence: "once", time: "09:00", date: "", days: [], zone: "Europe/London" };
    const html = renderToStaticMarkup(<GiveJob />);
    expect(html).toContain('<p class="hb-sb-runs-note" id="hb-runs-note">Choose a date.</p>');
    for (const label of ["Preview first run", "Create schedule"])
      expect(html).toMatch(new RegExp(`<button(?=[^>]*disabled="")(?=[^>]*aria-describedby="hb-runs-note")[^>]*>${label}</button>`));
  });

  it("names the zone in the Summary and offers no empty zone", () => {
    harness.values[zonePickerIndex] = true;
    const html = renderToStaticMarkup(<GiveJob />);
    expect(html).toContain("Europe/London time");
    expect(html).toMatch(/<select id="hb-zone">/);
    expect(html).toContain('<option value="Europe/London" selected="">Europe/London</option>');
    expect(html).not.toContain('<option value="">');
  });

  it.each(["", "Local"])("starts from the browser's zone when the saved zone is %o", (saved) => {
    const prefs = harness.prefs;
    harness.prefs = { ...prefs, timezone: saved };
    vi.spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions").mockReturnValue({ timeZone: "America/Chicago" } as Intl.ResolvedDateTimeFormatOptions);
    try {
      const html = renderToStaticMarkup(<GiveJob />);
      expect(html).toContain("<span>America/Chicago</span><span> · from this browser · </span>");
      expect(html).toContain("America/Chicago time");
    } finally {
      harness.prefs = prefs;
    }
  });
});

it("keeps a failed sample button action from escaping the transition", async () => {
  const error = new Error("Sample unavailable");
  harness.mutate.mockRejectedValue(error);
  const report = vi.spyOn(console, "error").mockImplementation(() => {});
  renderToStaticMarkup(<Schedules />);
  harness.buttons.find((button) => button.children === "Simulate a failure")!.onClick!();
  await expect(Promise.all(harness.tasks)).resolves.toBeDefined();
  expect(report).toHaveBeenCalledWith(error);
  expect(harness.message).not.toHaveBeenCalled();
});

it("keeps a sign-out failure from escaping the transition or reporting success", async () => {
  harness.demo = false;
  const error = new Error("Sign-out unavailable");
  vi.spyOn(api, "logout").mockRejectedValue(error);
  const report = vi.spyOn(console, "error").mockImplementation(() => {});
  renderToStaticMarkup(<Settings />);
  harness.buttons.find((button) => button.children === "Sign out")!.onClick!();
  await expect(Promise.all(harness.tasks)).resolves.toBeDefined();
  expect(report).toHaveBeenCalledWith(error);
  expect(harness.message).not.toHaveBeenCalled();
});

describe("Settings controls", () => {
  it.each([
    ["UTC", "UTC", '<option value="UTC" selected="">UTC</option><option value="Europe/London">Europe/London</option>'],
    ["Etc/GMT+3", "Etc/GMT+3", '<option value="UTC">UTC</option><option value="Etc/GMT+3" selected="">Etc/GMT+3</option><option value="Europe/London">Europe/London</option>'],
    // UTC and the saved alias stay selectable after picking another zone.
    ["Etc/GMT+3", "Europe/London", '<option value="UTC">UTC</option><option value="Etc/GMT+3">Etc/GMT+3</option><option value="Europe/London" selected="">Europe/London</option>'],
    // A chosen alias stays listed after another zone is saved.
    ["Europe/London", "Etc/GMT+3", '<option value="UTC">UTC</option><option value="Etc/GMT+3" selected="">Etc/GMT+3</option><option value="Europe/London">Europe/London</option>'],
  ])("lists UTC, the saved timezone %s and the chosen %s", (saved, chosen, options) => {
    vi.spyOn(Intl, "supportedValuesOf").mockReturnValue(["Europe/London"]);
    const prefs = harness.prefs;
    harness.prefs = { ...prefs, timezone: saved };
    harness.values[0] = { ...prefs, timezone: chosen };
    try {
      const html = renderToStaticMarkup(<Settings />);
      expect(Intl.supportedValuesOf).toHaveBeenCalledWith("timeZone");
      expect(html).toContain(`<select required="" aria-labelledby="timezone-label" aria-describedby="timezone-description">${options}</select>`);
    } finally { harness.prefs = prefs; }
  });

  it("starts an unset time zone at the browser's zone, in its own row outside Quiet hours", () => {
    vi.spyOn(Intl, "supportedValuesOf").mockReturnValue(["America/Chicago", "Europe/London"]);
    vi.spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions").mockReturnValue({ timeZone: "America/Chicago" } as Intl.ResolvedDateTimeFormatOptions);
    const prefs = harness.prefs;
    harness.prefs = { ...prefs, timezone: "" };
    try {
      const html = renderToStaticMarkup(<Settings />);
      const row = html.match(/<section class="hb-pref-line hb-timezone-line">.*?<\/section>/s)![0];
      expect(row).toContain('<strong id="timezone-label">Time zone</strong>');
      expect(row).toContain('<option value="America/Chicago" selected="">America/Chicago</option>');
      expect(row).not.toContain('<option value=""');
      expect(html.match(/<div class="hb-form-aside hb-quiet-fields">.*?<\/div>/s)![0]).not.toContain("timezone");
    } finally { harness.prefs = prefs; }
  });

  it("keeps a chosen zone in the browser's order, so arrow keys move through the list", () => {
    vi.spyOn(Intl, "supportedValuesOf").mockReturnValue(["Africa/Abidjan", "Africa/Accra", "Europe/London"]);
    harness.values[0] = { ...harness.prefs, timezone: "Africa/Accra" };
    expect(renderToStaticMarkup(<Settings />)).toContain('<select required="" aria-labelledby="timezone-label" aria-describedby="timezone-description"><option value="UTC">UTC</option><option value="Africa/Abidjan">Africa/Abidjan</option><option value="Africa/Accra" selected="">Africa/Accra</option><option value="Europe/London">Europe/London</option></select>');
  });

  it("falls back to a timezone field where the browser can't list timezones", () => {
    vi.stubGlobal("Intl", { ...Intl, supportedValuesOf: undefined });
    try {
      harness.values[0] = { ...harness.prefs, timezone: "Europe/London" };
      const html = renderToStaticMarkup(<Settings />);
      expect(html).toContain('<input required="" aria-labelledby="timezone-label" aria-describedby="timezone-description" value="Europe/London"/>');
      expect(html).not.toContain("<select");
    } finally { vi.unstubAllGlobals(); }
  });

  it("hides quiet time fields when off and exposes an explicit switch", () => {
    harness.values[0] = { ...harness.prefs, quietStart: "", quietEnd: "" };
    const html = renderToStaticMarkup(<Settings />);
    expect(html).toContain('aria-labelledby="quiet-hours-label" class="switch" type="button" role="switch" aria-checked="false"');
    expect(html).not.toContain('type="time"');
    expect(html).toContain("Delivery and quiet hours");
    expect(html).not.toContain("hb-badge");
  });
});


it("explains an empty source-check schedule and names what pausing stops", () => {
  const html = renderToStaticMarkup(<Schedules/>);
  expect(html).toContain("No sources to check yet");
  expect(html).toContain("Pause automatic source checks");
  expect(html).not.toContain("Next source check · —");
});
