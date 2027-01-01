import { renderToStaticMarkup } from "react-dom/server";
import type { ReactNode } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { api, type Bot } from "../api";
import { hearthApi, type Snapshot } from "../lib/model";
import { DeskProvider, useDesk, type Desk } from "./DeskProvider";
import { Conversation } from "./Hearth";

const hooks = vi.hoisted(() => ({ next: 0, slots: [] as unknown[], effects: [] as (() => void)[], cleanups: new Map<number, () => void>(), bot: "code-reviewer" }));
vi.mock("react", async original => {
  const slot = <T,>(initial: () => T) => {
    const at = hooks.next++;
    if (!(at in hooks.slots)) hooks.slots[at] = initial();
    return at;
  };
  const memo = <T,>(value: T, deps: unknown[]) => {
    const at = slot(() => undefined);
    const old = hooks.slots[at] as { value: T; deps: unknown[] } | undefined;
    const changed = !old || deps.some((dep, i) => !Object.is(dep, old.deps[i]));
    if (changed) hooks.slots[at] = { value, deps };
    return { at, changed, value: (hooks.slots[at] as { value: T }).value };
  };
  const effect = (run: () => void | (() => void), deps: unknown[]) => {
    const { at, changed } = memo(run, deps);
    if (changed) hooks.effects.push(() => {
      hooks.cleanups.get(at)?.();
      const cleanup = run();
      if (cleanup) hooks.cleanups.set(at, cleanup); else hooks.cleanups.delete(at);
    });
  };
  return {
    ...await original<typeof import("react")>(),
    useState: (initial: unknown) => {
      const at = slot(() => typeof initial === "function" ? initial() : initial);
      return [hooks.slots[at], (update: unknown) => { hooks.slots[at] = typeof update === "function" ? update(hooks.slots[at]) : update; }];
    },
    useRef: (initial: unknown) => hooks.slots[slot(() => ({ current: initial }))],
    useCallback: (value: unknown, deps: unknown[]) => memo(value, deps).value,
    useEffect: effect,
    useLayoutEffect: effect,
  };
});
vi.mock("react-router-dom", async original => ({
  ...await original<typeof import("react-router-dom")>(),
  useNavigate: () => vi.fn(),
  useParams: () => ({ botId: hooks.bot }),
  useSearchParams: () => [new URLSearchParams(), vi.fn()],
  useLocation: () => ({ state: null }),
  Link: ({ to, children }: { to: string; children: ReactNode }) => <a href={to}>{children}</a>,
}));
vi.mock("../components/ChatSessions", () => ({ useChatAsks: () => ({}) }));
vi.mock("./HobChat", () => ({ HobChat: ({ bot }: { bot: Bot }) => <p>Conversation with {bot.display_name}</p> }));

const reviewer = { id: "code-reviewer", display_name: "Code Reviewer", group_id: "crew", enabled: true } as Bot;
const snapshot = { jobs: [], artifacts: [], deliveries: [], schedules: [], monitors: [], prefs: { timezone: "UTC" } } as unknown as Snapshot;
let desk: Desk;
function Probe({ conversation }: { conversation: boolean }) { desk = useDesk(); return conversation ? <Conversation/> : null; }
function draw(conversation = false) {
  hooks.next = 0;
  const html = renderToStaticMarkup(<DeskProvider><Probe conversation={conversation}/></DeskProvider>);
  hooks.effects.splice(0).forEach(effect => effect());
  return html;
}

beforeEach(() => {
  vi.useFakeTimers();
  Object.assign(hooks, { next: 0, slots: [], effects: [], bot: "code-reviewer" });
  vi.stubGlobal("localStorage", { getItem: () => null });
  vi.stubGlobal("window", new EventTarget());
  vi.stubGlobal("document", Object.assign(new EventTarget(), { hidden: false }));
  vi.spyOn(api, "listBots").mockResolvedValue([]);
  vi.spyOn(api, "listGroups").mockResolvedValue([{ id: "crew", name: "Crew", is_default: true, bots: 0, revision: 1 }]);
  vi.spyOn(api, "session").mockResolvedValue({ user_id: "owner" });
  vi.spyOn(api, "activity").mockResolvedValue([]);
  vi.spyOn(api, "taskApprovals").mockResolvedValue({ records: [] });
  vi.spyOn(hearthApi, "get").mockResolvedValue(snapshot);
});
afterEach(() => {
  hooks.cleanups.forEach(cleanup => cleanup());
  hooks.cleanups.clear();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("keeps a new arrival through stale reloads until the list acknowledges it", async () => {
  draw();
  await vi.advanceTimersByTimeAsync(0);
  draw();
  desk.arrive(reviewer);
  await desk.reloadTeam();
  draw();
  expect(desk.bots.map(bot => bot.id)).toEqual(["code-reviewer"]);
  expect(desk.roster.map(bot => bot.id)).toEqual(["code-reviewer"]);
  await desk.reloadTeam();
  draw();
  expect(desk.bots.map(bot => bot.id)).toEqual(["code-reviewer"]);
  vi.mocked(api.listBots).mockResolvedValue([{ ...reviewer, description: "Read back" }]);
  await vi.advanceTimersByTimeAsync(2200);
  draw();
  expect(desk.bots).toMatchObject([{ id: "code-reviewer", description: "Read back" }]);
  const reads = vi.mocked(api.listBots).mock.calls.length;
  await vi.advanceTimersByTimeAsync(2200);
  expect(api.listBots).toHaveBeenCalledTimes(reads);
  vi.mocked(api.listBots).mockResolvedValue([]);
  await desk.reloadTeam();
  draw();
  expect(desk.bots).toEqual([]);
});

it("lets an explicit removal discard an arrival before it is read back", async () => {
  draw();
  await vi.advanceTimersByTimeAsync(0);
  draw();
  desk.arrive(reviewer);
  draw();
  desk.setRoster(bots => bots.filter(bot => bot.id !== "code-reviewer"));
  draw();
  await desk.reloadTeam();
  draw();
  expect(desk.bots).toEqual([]);
  const reads = vi.mocked(api.listBots).mock.calls.length;
  await vi.advanceTimersByTimeAsync(2200);
  expect(api.listBots).toHaveBeenCalledTimes(reads);
});

it("opens a missing conversation while reloading, then shows the hob read back", async () => {
  draw();
  await vi.advanceTimersByTimeAsync(0);
  let answer!: (bots: Bot[]) => void;
  vi.mocked(api.listBots).mockReturnValueOnce(new Promise(resolve => { answer = resolve; }));
  const opening = draw(true);
  expect(opening).toContain("Opening the conversation…");
  expect(opening).not.toContain("Conversation unavailable");
  expect(opening).not.toContain("Back to Home");
  expect(draw(true)).toContain("Opening the conversation…");
  answer([reviewer]);
  await vi.advanceTimersByTimeAsync(0);
  expect(draw(true)).toContain("Conversation with Code Reviewer");
  expect(api.listBots).toHaveBeenCalledTimes(2);
});

it("declares a conversation unavailable only after one completed lookup per address", async () => {
  draw();
  await vi.advanceTimersByTimeAsync(0);
  expect(draw(true)).toContain("Opening the conversation…");
  await vi.advanceTimersByTimeAsync(0);
  expect(draw(true)).toContain("Conversation unavailable");
  expect(draw(true)).toContain("Back to Home");
  expect(api.listBots).toHaveBeenCalledTimes(2);
  hooks.bot = "another-hob";
  expect(draw(true)).toContain("Opening the conversation…");
  await vi.advanceTimersByTimeAsync(0);
  expect(draw(true)).toContain("Conversation unavailable");
  expect(api.listBots).toHaveBeenCalledTimes(3);
});
