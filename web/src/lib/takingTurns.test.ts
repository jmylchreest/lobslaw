import { expect, it } from "vitest";
import { takingTurns } from "./takingTurns";

it("skips a poll while one runs, and lets a pressing call wait its turn", async () => {
  const ran: boolean[] = [], waiting: (() => void)[] = [];
  const run = takingTurns(pressing => new Promise(done => { ran.push(pressing); waiting.push(done); }));
  void run();
  await Promise.resolve();
  void run();
  const last = run(true);
  await new Promise(done => setTimeout(done));
  expect(ran).toEqual([false]);
  waiting[0]();
  await new Promise(done => setTimeout(done));
  expect(ran).toEqual([false, true]);
  waiting[1]();
  await last;
  void run();
  await new Promise(done => setTimeout(done));
  expect(ran).toEqual([false, true, false]);
});
