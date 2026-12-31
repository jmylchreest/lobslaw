import { expect, it } from "vitest";
import type { Bot } from "../../api";
import { workshopPortraits } from "./HobPortrait";

it("assigns ten different portraits even with repeated role names", () => {
  const bots = ["bracken", "fern", "pip", "second-fern", "third-fern", "rowan", "hazel", "ash", "moss", "hazel-2"].map(id => ({ id } as Bot));
  const slots = workshopPortraits(bots);
  expect(new Set(slots.values()).size).toBe(10);
  expect(workshopPortraits(bots.reverse())).toEqual(slots);
});
