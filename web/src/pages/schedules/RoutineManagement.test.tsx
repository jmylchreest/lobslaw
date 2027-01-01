import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { RoutineHistory } from "../../lib/model";
import { request } from "../../api";
import { Schedules } from "./Schedules";

const fixture = vi.hoisted(() => ({
  index: 0, refIndex: 0, effectIndex: 0, values: [] as unknown[], refs: [] as { current: unknown }[],
  deps: [] as unknown[][], effects: [] as (() => unknown)[], cleanups: [] as unknown[],
  buttons: [] as { children: unknown; onClick?: () => void }[],
  editor: undefined as undefined | { botId: string; id: string; onClose: () => void; onSaved: () => void }, phone: false,
}));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useState: (initial: unknown) => {
    const index = fixture.index++;
    if (!(index in fixture.values)) fixture.values[index] = typeof initial === "function" ? initial() : initial;
    return [fixture.values[index], (value: unknown) => { fixture.values[index] = typeof value === "function" ? value(fixture.values[index]) : value; }];
  },
  useRef: (initial: unknown) => fixture.refs[fixture.refIndex++] ??= { current: initial },
  useEffect: (effect: () => unknown, deps: unknown[]) => {
    const index = fixture.effectIndex++;
    if (fixture.deps[index]?.every((value, i) => value === deps[i])) return;
    fixture.deps[index] = deps;
    fixture.effects.push(effect);
  },
}));
vi.mock("react/jsx-runtime", async original => {
  const actual = await original<typeof import("react/jsx-runtime")>();
  function capture(type: unknown, props: Record<string, unknown>, key?: string) {
    if (type === "button") fixture.buttons.push(props as (typeof fixture.buttons)[number]);
    return actual.jsx(type as never, props, key);
  }
  return { ...actual, jsx: capture, jsxs: capture };
});
vi.mock("react/jsx-dev-runtime", async original => {
  const actual = await original<typeof import("react/jsx-dev-runtime")>();
  const jsxDEV: typeof actual.jsxDEV = (type, props, key, isStaticChildren, source, self) => {
    if (type === "button") fixture.buttons.push(props as (typeof fixture.buttons)[number]);
    return actual.jsxDEV(type, props, key, isStaticChildren, source, self);
  };
  return { ...actual, jsxDEV };
});
vi.mock("../../components/RoutineEditor", () => ({ RoutineEditor: (props: typeof fixture.editor) => { fixture.editor = props; return <p>Edit schedule</p>; } }));
vi.mock("../../api", async original => ({ ...await original<typeof import("../../api")>(), request: vi.fn() }));
vi.mock("../../frame/WorkspaceHeader", () => ({ usePhoneLayout: () => fixture.phone }));
vi.mock("../../frame/DeskProvider", () => ({ useDesk: () => ({
  state: { prefs: { timezone: "UTC" }, schedules: [], monitors: [], jobs: [] }, bots: [], team: undefined, mutate: vi.fn(), setMessage: vi.fn(), reload: vi.fn(),
}) }));
const routine: RoutineHistory = { id: "routine", source: "bot", owner: "alice", bot: "fern", title: "Bins", timezone: "Europe/London", schedule: "CRON_TZ=Europe/London 0 9 * * 1", paused: false, history: [] };
async function render() {
  fixture.index = 0; fixture.refIndex = 0; fixture.effectIndex = 0; fixture.buttons = []; fixture.editor = undefined;
  const html = renderToStaticMarkup(<MemoryRouter><Schedules /></MemoryRouter>);
  for (const effect of fixture.effects.splice(0)) fixture.cleanups.push(effect());
  await Promise.resolve();
  return html;
}
beforeEach(() => {
  fixture.values = []; fixture.refs = []; fixture.deps = []; fixture.effects = []; fixture.cleanups = [];
  vi.mocked(request).mockReset().mockResolvedValue([routine]);
  vi.useFakeTimers();
});
afterEach(() => {
  for (const cleanup of fixture.cleanups) if (typeof cleanup === "function") cleanup();
  vi.useRealTimers();
});

it.each([false, true])("opens the routine editor and reads a fresh list after saving on phone=%s", async phone => {
  fixture.phone = phone;
  await render();
  expect(await render()).toContain("Mondays at 09:00 (Europe/London)");
  const edit = fixture.buttons.find(button => button.children === "Edit or delete");
  expect(edit).toBeDefined();
  edit!.onClick!();
  await render();
  expect(fixture.editor).toMatchObject({ botId: "fern", id: "routine" });
  const editor = fixture.editor!;
  vi.mocked(request).mockResolvedValue([{ ...routine, title: "New bins" }]);
  editor.onSaved();
  await render();
  expect(fixture.editor).toBeUndefined();
  expect(request).toHaveBeenCalledTimes(2);
  expect(request).toHaveBeenLastCalledWith("/v1/hearth/routine-history", expect.objectContaining({ signal: expect.any(AbortSignal) }));
  expect(await render()).toContain("New bins");
});
