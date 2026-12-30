import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { scale, Slider } from "./Slider";

it("keeps a narrow range as it is", () => {
  const range = scale(1, 500);
  expect([range.min, range.max, range.at(25), range.value(26, 25)]).toEqual([1, 500, 25, 26]);
});

it("spreads a very wide range, reaches both ends and never sticks", () => {
  const range = scale(1, 1_000_000);
  expect([range.at(1), range.at(1000), range.at(1_000_000)]).toEqual([0, 500, 1000]);
  expect([range.value(0, 5), range.value(1000, 5)]).toEqual([1, 1_000_000]);
  expect(range.value(range.at(1) + 1, 1)).toBe(2);
  let value = 4000;
  for (let step = 0; step < 20; step++) {
    const next = range.value(range.at(value) + 1, value);
    expect(next).toBeGreaterThan(value);
    value = next;
  }
});

it("says its value in words, and sits at the end when there is none", () => {
  const html = renderToStaticMarkup(<Slider label="Tool calls" value={undefined} valueText="Unlimited" min={1} max={500} onChange={() => {}} />);
  expect(html).toContain('aria-label="Tool calls" aria-valuetext="Unlimited" min="1" max="500" value="500"');
});
