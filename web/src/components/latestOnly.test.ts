import { expect, it } from "vitest";
import { latestOnly } from "./ui";

it("drops an earlier response that arrives after a later one", async () => {
  const generation = latestOnly();
  const shown: string[] = [];
  let finishFirst!: (value: string) => void;
  let finishSecond!: (value: string) => void;
  const load = (promise: Promise<string>) => {
    const latest = generation.start();
    return promise.then(value => { if (latest()) shown.push(value); });
  };
  const first = load(new Promise(resolve => { finishFirst = resolve; }));
  const second = load(new Promise(resolve => { finishSecond = resolve; }));
  finishSecond("new");
  await second;
  finishFirst("stale");
  await first;
  expect(shown).toEqual(["new"]);
});

it("drops every response after cancel", async () => {
  const generation = latestOnly();
  const latest = generation.start();
  generation.cancel();
  expect(latest()).toBe(false);
});
