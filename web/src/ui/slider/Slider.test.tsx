import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { scale, Slider } from "./Slider";

it("keeps a narrow range as it is", () => {
  const range = scale(1, 500);
  expect([range.min, range.max, range.at(25), range.value(26), range.wide]).toEqual([1, 500, 25, 26, false]);
});

it("spreads a very wide range, reaches both ends and never sticks", () => {
  const range = scale(1, 1_000_000);
  expect([range.at(1), range.at(1000), range.at(1_000_000)]).toEqual([0, 500, 1000]);
  expect([range.value(0), range.value(1000)]).toEqual([1, 1_000_000]);
  expect([range.step(1, 1), range.step(2, -1)]).toEqual([2, 1]);
  let value = 4000;
  for (let step = 0; step < 20; step++) {
    const next = range.step(value, 1);
    expect(next).toBeGreaterThan(value);
    value = next;
  }
});

it("gives a drag the same number for the same place, down to zero", () => {
  const range = scale(0, 1_000_000);
  // Arrow key nudges once leaked into dragging and made the number flicker.
  expect([range.value(1), range.value(1)]).toEqual([1, 1]);
  expect([range.value(0), range.step(1, -1)]).toEqual([0, 0]);
});

it("says its value in words, and sits at the end when there is none", () => {
  const html = renderToStaticMarkup(<Slider label="Tool calls" value={undefined} valueText="Unlimited" min={1} max={500} onChange={() => {}} />);
  expect(html).toContain('aria-label="Tool calls" aria-valuetext="Unlimited" min="1" max="500" value="500"');
});
