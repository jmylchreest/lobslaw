import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, expect, it, vi } from "vitest";
import type { Bot, Group, ToolInfo } from "../../api";
import { hobStarters } from "../../hearth/hobStarters";
import { kept } from "../../lib/kept";
import { emptyAdd } from "../../lib/newHob";
import { AddHob } from "./AddHob";

const tools = vi.hoisted(() => ({ data: null as ToolInfo[] | null, error: null as Error | null, loading: false }));
vi.mock("react-router-dom", () => ({ useNavigate: () => vi.fn() }));
vi.mock("../../components/ui", () => ({ useLoad: () => ({ ...tools, reload: vi.fn() }) }));

const team = { id: "crew", name: "Crew", bots: 3 } as Group;
const page = (props: { asked?: string; team?: Group; hobs?: Bot[] } = {}) =>
  renderToStaticMarkup(<AddHob team={props.team ?? team} hobs={props.hobs ?? []} asked={props.asked} reload={async () => {}}
    kept={kept(emptyAdd)} arrive={() => {}} say={() => {}} />);

beforeEach(() => Object.assign(tools, { data: hobStarters.flatMap(s => s.tools).map(name => ({ name })), error: null, loading: false }));

it("offers each starter and your own, with the one a link names chosen", () => {
  const html = page({ asked: "Watchkeeper" });
  for (const starter of hobStarters) expect(html).toContain(`<strong>${starter.name}</strong>`);
  expect(html).toContain("Your own hob");
  expect(html.match(/aria-pressed="true"[^>]*>.*?<strong>(.*?)<\/strong>/)?.[1]).toBe("Watchkeeper");
  expect(html).toContain("Read a web page, set up a watch and check the time.");
  expect(html).toContain("Welcome Watchkeeper in");
  expect(page({ asked: "Nobody" })).toContain("Welcome Researcher in");
});

it("lists only what will be sent, and says what is left out", () => {
  tools.data = [{ name: "fetch_url" }];
  const html = page({ asked: "Watchkeeper" });
  expect(html).toContain("<p>Read a web page.</p>");
  expect(html).toContain("Only the tools listed. Tools added later start off.");
  expect(html).toContain("so it starts without: Set up a watch, Check the time.");
});

it("will not start a starter with none of its tools, or before they are listed", () => {
  tools.data = [];
  expect(page()).toContain("Connect one of its tools first.");
  Object.assign(tools, { data: null, error: new Error("Offline.") });
  expect(page()).toContain("Tools could not be listed. Offline.");
  expect(page()).toContain(">Try again</button>");
});

it("says a workshop is full before anything is typed", () => {
  const html = page({ team: { ...team, bots: 10 } });
  expect(html).toContain("This workshop already has 10 hobs.");
  expect(html.match(/<input[^>]*disabled=""/g)!.length).toBeGreaterThan(1);
});

it("says when the name is already a hob", () => {
  expect(page({ hobs: [{ id: "researcher" } as Bot] })).toContain("You already have a hob with the ID researcher.");
});
