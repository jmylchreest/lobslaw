import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { ChangeRequest, focusChangeRequest } from "./ChangeRequest";

type Props = Parameters<typeof ChangeRequest>[0];
type Captured = Record<string, any>;
const harness = vi.hoisted(() => ({
  ask: false,
  effects: [] as (() => (() => void) | undefined)[],
  elements: [] as { type: unknown; props: Captured }[],
}));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useState: () => [harness.ask, (value: boolean) => { harness.ask = value; }],
  useEffect: (effect: () => (() => void) | undefined) => { harness.effects.push(effect); },
}));
function capture(type: unknown, props: Captured) { harness.elements.push({ type, props }); }
vi.mock("react/jsx-runtime", async original => {
  const actual = await original<typeof import("react/jsx-runtime")>();
  const jsx = (type: unknown, props: Captured, key?: string) => {
    capture(type, props);
    return actual.jsx(type as never, props, key);
  };
  return { ...actual, jsx, jsxs: jsx };
});
vi.mock("react/jsx-dev-runtime", async original => {
  const actual = await original<typeof import("react/jsx-dev-runtime")>();
  const jsxDEV: typeof actual.jsxDEV = (type, props, ...rest) => {
    capture(type, props as Captured);
    return actual.jsxDEV(type, props, ...rest);
  };
  return { ...actual, jsxDEV };
});
const props = (extra: Partial<Props> = {}): Props => ({
  hob: "Pip", others: [{ id: "fern", name: "Fern" }], text: "Check the totals", onText: vi.fn(),
  target: "", onTarget: vi.fn(), action: vi.fn(), onSubmit: vi.fn(), busy: false, disabled: false, onClose: vi.fn(), onAsk: vi.fn(), ...extra,
});
const find = (type: string, match: (props: Captured) => boolean = () => true) => harness.elements.find(el => el.type === type && match(el.props))!.props;
const render = (value = props()) => renderToStaticMarkup(<ChangeRequest {...value} />);
beforeEach(() => { harness.ask = false; harness.effects = []; harness.elements = []; });
afterEach(() => vi.unstubAllGlobals());

it("opens a native modal, focuses the field and closes on backdrop or Escape", () => {
  const value = props();
  const html = render(value);
  const element = { open: false, showModal: vi.fn(() => { element.open = true; }), close: vi.fn() };
  const dialog = find("dialog");
  dialog.ref.current = element;
  const cleanup = harness.effects[0]();
  expect(element.showModal).toHaveBeenCalledOnce();
  expect(html).toContain('<dialog');
  expect(html).toContain('aria-labelledby=');
  expect(find("textarea")).toMatchObject({ autoFocus: true, rows: 3, maxLength: 4000 });
  dialog.onClick({ target: {}, currentTarget: element });
  expect(element.close).not.toHaveBeenCalled();
  dialog.onClick({ target: element, currentTarget: element });
  expect(element.close).toHaveBeenCalledOnce();
  expect(dialog.onCancel).toBeUndefined();
  dialog.onClose();
  expect(value.onClose).not.toHaveBeenCalled();
  cleanup?.();
  expect(element.close).toHaveBeenCalledTimes(2);
  element.open = false;
  dialog.onClose();
  expect(value.onClose).toHaveBeenCalledOnce();
});

it("keeps the form action and hand-off chips with native radio semantics", () => {
  const value = props({ target: "fern" });
  const html = render(value);
  expect(html).toContain('Change this report');
  expect(html).toContain('<legend>Who should take it?</legend>');
  expect(html).not.toContain('<select');
  expect(html).toMatch(/type="radio"[^>]*checked="" value="fern"/);
  expect(html).toContain('>Hand off</button>');
  find("input", p => p.value === "").onChange();
  expect(value.onTarget).toHaveBeenCalledWith("");
  expect(find("form")).toMatchObject({ action: value.action, onSubmit: value.onSubmit });
});

it("switches to Ask about it and opens chat with the typed question after closing", () => {
  const value = props();
  render(value);
  find("button", p => [p.children].flat().includes("Ask about it")).onClick();
  harness.elements = [];
  const html = render(value);
  expect(html).toContain('Ask about this report');
  expect(html).toMatch(/aria-pressed="true"[^>]*>Ask about it/);
  expect(html).toContain('Your question');
  expect(html).not.toContain('Who should take it?');
  const close = vi.fn();
  find("dialog").ref.current = { close };
  expect(find("form").onSubmit).toBeUndefined();
  find("form").action();
  expect(close).toHaveBeenCalledOnce();
  expect(value.onAsk).not.toHaveBeenCalled();
  find("dialog").onClose();
  expect(value.onAsk).toHaveBeenCalledWith("Check the totals");
  expect(value.action).not.toHaveBeenCalled();
});

it("shows errors and busy state inside the sheet", () => {
  const html = render(props({ problem: "No reply. Check Jobs.", busy: true }));
  expect(html).toContain('role="alert"');
  expect(html).toContain('No reply. Check Jobs.');
  expect(html).toMatch(/<button[^>]*disabled=""[^>]*aria-busy="true"[^>]*>Ask for changes/);
});

it("keeps Cancel and Close available without submitting, and deep links open the trigger", () => {
  render();
  const close = vi.fn();
  find("dialog").ref.current = { close };
  find("button", p => p.children === "Cancel").onClick();
  find("button", p => p.title === "Close").onClick();
  expect(close).toHaveBeenCalledTimes(2);
  const click = vi.fn();
  const getElementById = vi.fn(() => ({ click }));
  vi.stubGlobal("document", { getElementById });
  focusChangeRequest();
  expect(getElementById).toHaveBeenCalledWith("hb-followup-open");
  expect(click).toHaveBeenCalledOnce();
});
