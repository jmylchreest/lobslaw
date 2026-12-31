import { afterEach, beforeEach, expect, it, vi } from "vitest";

// Just enough of React and a page to run the hook with no browser.
const kept = vi.hoisted(() => ({ slots: [] as unknown[], next: 0, effects: [] as (() => () => void)[] }));
vi.mock("react", () => {
  const slot = <T,>(initial: T) => { const at = kept.next++; if (!(at in kept.slots)) kept.slots[at] = initial; return at; };
  return {
    useState: (initial: unknown) => { const at = slot(initial); return [kept.slots[at], (value: unknown) => { kept.slots[at] = value; }]; },
    useRef: (initial: unknown) => kept.slots[slot({ current: initial })],
    useLayoutEffect: (effect: () => () => void) => { kept.effects.push(effect); },
  };
});

let page: EventTarget, top: number, scrolled: number, changed: () => void, sent: number;
let press: () => void, held: () => boolean, leave: () => void;
const fire = (type: string, fields = {}) => page.dispatchEvent(Object.assign(new Event(type), fields));
const key = (type: "keydown" | "keyup", name: string, repeat = false) => fire(type, { key: name, repeat });
const move = (by: number) => { top += by; changed(); };

beforeEach(async () => {
  vi.useFakeTimers();
  page = new EventTarget();
  top = 300;
  scrolled = 0;
  sent = 0;
  class Watcher { constructor(look: () => void) { changed = look; } observe() {} disconnect() {} }
  vi.stubGlobal("window", page);
  vi.stubGlobal("document", Object.assign(new EventTarget(), { visibilityState: "visible", body: {} }));
  vi.stubGlobal("MutationObserver", Watcher);
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  Object.assign(kept, { slots: [], next: 0, effects: [] });
  vi.resetModules();
  const { useHeldWhileNew } = await import("./holdNew");
  const draw = () => { kept.next = 0; return useHeldWhileNew("one"); };
  const box = { querySelectorAll: () => [{ getBoundingClientRect: () => ({ x: 0, y: top - scrolled, width: 90, height: 44 }) }], scrollLeft: 0, get scrollTop() { return scrolled; }, parentElement: null };
  Object.assign(draw().box ?? {}, { current: box });
  leave = kept.effects[0]();
  changed ??= () => {};
  press = () => draw().guard(() => { sent++; })();
  held = () => draw().fresh;
});
afterEach(() => { leave(); vi.useRealTimers(); vi.unstubAllGlobals(); });

it("takes a press with no key or pointer behind it, but not while held", () => {
  press();
  expect([sent, held()]).toEqual([0, true]);
  vi.advanceTimersByTime(1000);
  press();
  expect([sent, held()]).toEqual([1, false]);
});

it("holds again when the choices move, however they came to", () => {
  vi.advanceTimersByTime(5000);
  move(81);
  // Before anything is drawn again.
  press();
  expect([sent, held()]).toEqual([0, true]);
  vi.advanceTimersByTime(900);
  move(-33);
  vi.advanceTimersByTime(900);
  press();
  expect(sent, "a second move didn't start the moment again").toBe(0);
  vi.advanceTimersByTime(100);
  press();
  expect(sent).toBe(1);
});

it("refuses a press begun before the choices moved", () => {
  vi.advanceTimersByTime(5000);
  fire("pointerdown");
  move(33);
  vi.advanceTimersByTime(1000);
  fire("mouseup");
  press();
  expect(sent).toBe(0);
});

it("notices choices that slid with nothing to say so", () => {
  vi.advanceTimersByTime(500);
  top += 60;
  vi.advanceTimersByTime(500);
  press();
  expect(sent).toBe(0);
  vi.advanceTimersByTime(1000);
  press();
  expect(sent).toBe(1);
});

it("measures once more at the press, for a slide nothing reports", () => {
  vi.advanceTimersByTime(5000);
  top += 54;
  press();
  expect([sent, held()]).toEqual([0, true]);
});

it("notices a move even while the page is being scrolled", () => {
  vi.advanceTimersByTime(5000);
  top += 54;
  scrolled += 200;
  changed();
  press();
  expect(sent).toBe(0);
});

it("takes a click after Command and Enter, though Enter is never let go", () => {
  vi.advanceTimersByTime(500);
  fire("keydown", { key: "Enter", metaKey: true, repeat: false });
  key("keyup", "Meta");
  vi.advanceTimersByTime(5000);
  press();
  expect(sent).toBe(1);
});

it("keeps a Space pressed on its own when Command is tapped", () => {
  key("keydown", " ");
  key("keyup", "Meta");
  vi.advanceTimersByTime(1300);
  key("keyup", " ");
  press();
  expect(sent).toBe(0);
});

it("lets the page scroll behind choices that stay put, then still notices a move", () => {
  vi.advanceTimersByTime(1000);
  [top, scrolled] = [top + 400, 400];
  press();
  expect(sent).toBe(1);
  // Their own list scrolls next.
  scrolled += 60;
  press();
  expect(sent).toBe(2);
  move(54);
  press();
  expect(sent).toBe(2);
});

it("lets the reader scroll, and ignores a slight lift", () => {
  vi.advanceTimersByTime(1000);
  scrolled += 400;
  move(-2);
  press();
  expect(sent).toBe(1);
});

it.each([
  ["Space", () => key("keydown", " "), () => key("keyup", "Shift"), () => key("keyup", " ")],
  ["Space, with Enter tapped", () => key("keydown", " "), () => { key("keydown", "Enter"); key("keyup", "Enter"); }, () => key("keyup", " ")],
  ["a mouse button", () => fire("pointerdown"), () => key("keyup", "Shift"), () => fire("mouseup")],
  ["a mouse button, with Enter tapped", () => fire("pointerdown"), () => { key("keydown", "Enter"); key("keyup", "Enter"); }, () => fire("mouseup")],
  ["Space, across another window", () => { fire("blur"); key("keydown", " ", true); }, () => {}, () => key("keyup", " ")],
] as const)("remembers %s pressed during the hold, whatever else is let go", (_, down, other, up) => {
  down();
  other();
  vi.advanceTimersByTime(1300);
  up();
  press();
  expect(sent).toBe(0);
  vi.advanceTimersByTime(1);
  press();
  expect(sent, "the press was never forgotten").toBe(1);
});

it.each([
  ["a key let go in another window", () => { key("keydown", "Enter"); fire("blur"); }],
  ["a long touch", () => { fire("pointerdown"); fire("pointerup"); }],
  ["a right click", () => fire("pointerdown", { button: 2 })],
])("forgets %s, so a screen reader still works", (_, begin) => {
  begin();
  vi.advanceTimersByTime(1000);
  press();
  expect(sent).toBe(1);
});

it("keeps an early press when only a field inside loses focus", () => {
  key("keydown", " ");
  const inside = new Event("blur");
  Object.defineProperty(inside, "target", { value: {} });
  page.dispatchEvent(inside);
  vi.advanceTimersByTime(1000);
  press();
  expect(sent).toBe(0);
});
