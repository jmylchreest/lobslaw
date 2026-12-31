import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Settings } from "./Settings";

const desk = vi.hoisted(() => ({ prefs: {} as Record<string, unknown>, demo: false }));

vi.mock("../../frame/DeskProvider", () => ({
  useDesk: () => ({
    state: { demo: desk.demo, prefs: desk.prefs, deliveries: [] },
    user: "user:owner", bots: [], team: undefined,
    prefSaving: { pending: {}, status: {}, save: () => {}, watch: () => () => {} },
  }),
}));
vi.mock("../../components/Pwa", () => ({ InstallApp: () => null }));
vi.mock("../../components/PushControls", () => ({ PushControls: () => null }));

const render = () => renderToStaticMarkup(<MemoryRouter><Settings /></MemoryRouter>);
const options = (html: string) => [...html.match(/<select aria-label="Time zone".*?<\/select>/)![0].matchAll(/<option value="([^"]+)"( selected="")?>/g)].map(([, zone, on]) => on ? `*${zone}` : zone);

beforeEach(() => {
  desk.prefs = { timezone: "Europe/London", quietStart: "22:00", quietEnd: "07:00", sound: true };
  desk.demo = false;
  vi.spyOn(Intl, "supportedValuesOf").mockReturnValue(["Africa/Accra", "Europe/London"]);
});
afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); });

describe("Settings", () => {
  it.each([
    ["UTC", ["*UTC", "Africa/Accra", "Europe/London"]],
    ["Etc/GMT+3", ["UTC", "*Etc/GMT+3", "Africa/Accra", "Europe/London"]],
    ["Africa/Accra", ["UTC", "*Africa/Accra", "Europe/London"]],
  ])("lists UTC and the saved zone %s in the browser's order", (timezone, listed) => {
    desk.prefs.timezone = timezone;
    expect(options(render())).toEqual(listed);
  });

  it("offers the browser's zone until one is saved", () => {
    desk.prefs.timezone = "";
    vi.spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions").mockReturnValue({ timeZone: "America/Chicago" } as Intl.ResolvedDateTimeFormatOptions);
    const html = render();
    expect(options(html)).toContain("*America/Chicago");
    expect(html).toContain("Use this zone");
    desk.prefs.timezone = "Europe/London";
    expect(render()).not.toContain("Use this zone");
  });

  it("falls back to a text field where the browser can't list zones", () => {
    vi.stubGlobal("Intl", { ...Intl, DateTimeFormat: Intl.DateTimeFormat, supportedValuesOf: undefined });
    expect(render()).toMatch(/<input required="" aria-labelledby="[^"]+" aria-describedby="[^"]+" value="Europe\/London"\/>/);
  });

  it("shows the quiet times only while quiet hours are on", () => {
    expect(render()).toContain('type="time"');
    desk.prefs = { ...desk.prefs, quietStart: "", quietEnd: "" };
    expect(render()).not.toContain('type="time"');
  });

  it("offers sample accounts in the sample, and signing out in a live workshop", () => {
    const live = render();
    expect(live).toContain(">Sign out</button>");
    expect(live).not.toContain("Use sample owner");
    desk.demo = true;
    const sample = render();
    expect(sample).toContain(">Use sample reviewer</button>");
    expect(sample).not.toContain(">Sign out</button>");
    expect(sample).toContain("Available in a live workshop");
  });

  it("needs no Save button for preferences", () => {
    expect(render()).not.toContain("Save preferences");
  });
});
