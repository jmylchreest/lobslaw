import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, expect, it, vi } from "vitest";
import { RoutineEditor } from "./RoutineEditor";
import { api } from "../api";

const fixture = vi.hoisted(() => ({
  index: 0, values: [] as unknown[], form: undefined as unknown as { onSubmit: (event: { preventDefault: () => void }) => Promise<void> },
  buttons: [] as { children: unknown; onClick?: () => Promise<void> }[],
  routine: { id: "routine", name: "Bins", prompt: "Put the bins out", schedule: "CRON_TZ=Europe/London 0 9 * * 1", enabled: true, handler_ref: "agent:turn" },
}));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useState: (initial: unknown) => {
    const index = fixture.index++;
    return [index in fixture.values ? fixture.values[index] : initial, (value: unknown) => { fixture.values[index] = value; }];
  },
}));
vi.mock("react/jsx-runtime", async original => {
  const actual = await original<typeof import("react/jsx-runtime")>();
  function capture(type: unknown, props: Record<string, unknown>, key?: string) {
    if (type === "form") fixture.form = props as typeof fixture.form;
    if (type === "button") fixture.buttons.push(props as (typeof fixture.buttons)[number]);
    return actual.jsx(type as never, props, key);
  }
  return { ...actual, jsx: capture, jsxs: capture };
});
vi.mock("react/jsx-dev-runtime", async original => {
  const actual = await original<typeof import("react/jsx-dev-runtime")>();
  const jsxDEV: typeof actual.jsxDEV = (type, props, key, isStaticChildren, source, self) => {
    if (type === "form") fixture.form = props as typeof fixture.form;
    if (type === "button") fixture.buttons.push(props as (typeof fixture.buttons)[number]);
    return actual.jsxDEV(type, props, key, isStaticChildren, source, self);
  };
  return { ...actual, jsxDEV };
});
vi.mock("./ui", async original => ({
  ...await original<typeof import("./ui")>(),
  useLoad: () => ({ data: { routines: [fixture.routine], bots: [{ id: "fern", display_name: "Fern" }, { id: "pip", display_name: "Pip" }] } }),
}));
beforeEach(() => { fixture.index = 0; fixture.values = []; fixture.buttons = []; vi.restoreAllMocks(); });

it("opens the saved job and timing, then saves changes through the routine API", async () => {
  fixture.values = ["New bins", "Use the blue bin", "pip", "10:30", "2", "Europe/London", true];
  const saved = vi.fn();
  const edit = vi.spyOn(api, "editRoutine").mockResolvedValue();
  const html = renderToStaticMarkup(<RoutineEditor botId="fern" id="routine" onClose={vi.fn()} onSaved={saved} />);
  expect(html).toContain("Every Monday at 09:00 · Europe/London");
  expect(html).toContain("Edit schedule");
  expect(html).toContain("Delete schedule");
  await fixture.form.onSubmit({ preventDefault: vi.fn() });
  expect(edit).toHaveBeenCalledExactlyOnceWith("fern", "routine", { name: "New bins", prompt: "Use the blue bin", bot: "pip", schedule: "CRON_TZ=Europe/London 30 10 * * 2" });
  expect(saved).toHaveBeenCalledOnce();
});

it("keeps the routine when confirmation is cancelled and deletes after confirmation", async () => {
  const confirm = vi.fn().mockReturnValue(false);
  vi.stubGlobal("window", { confirm });
  try {
    const remove = vi.spyOn(api, "deleteRoutine").mockResolvedValue();
    const saved = vi.fn();
    renderToStaticMarkup(<RoutineEditor botId="fern" id="routine" onClose={vi.fn()} onSaved={saved} />);
    const button = fixture.buttons.find(button => button.children === "Delete schedule")!;
    await button.onClick!();
    expect(remove).not.toHaveBeenCalled();
    expect(saved).not.toHaveBeenCalled();
    confirm.mockReturnValue(true);
    await button.onClick!();
    expect(confirm).toHaveBeenCalledWith(expect.stringContaining("Delete “Bins”?"));
    expect(remove).toHaveBeenCalledExactlyOnceWith("fern", "routine");
    expect(saved).toHaveBeenCalledOnce();
  } finally { vi.unstubAllGlobals(); }
});


it("preserves the saved timing when only the job changes", async () => {
  fixture.values[0] = "Renamed bins";
  const edit = vi.spyOn(api, "editRoutine").mockResolvedValue();
  const html = renderToStaticMarkup(<RoutineEditor botId="fern" id="routine" onClose={vi.fn()} onSaved={vi.fn()} />);
  expect(html).toContain('<dialog class="hb-new-job" aria-label="Edit schedule">');
  await fixture.form.onSubmit({ preventDefault: vi.fn() });
  expect(edit).toHaveBeenCalledWith("fern", "routine", expect.objectContaining({ name: "Renamed bins", schedule: fixture.routine.schedule }));
});
