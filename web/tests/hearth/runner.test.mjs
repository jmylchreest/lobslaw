import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { runParts } from "./runner.mjs";

let folder;
const part = (name, body) => writeFileSync(join(folder, `${name}.mjs`), body);
const alive = pid => { try { process.kill(pid, 0); return true; } catch { return false; } };
const pids = () => readFileSync(join(folder, "pids"), "utf8").trim().split("\n").map(Number);

beforeEach(() => {
  folder = mkdtempSync(join(tmpdir(), "hob-parts-"));
  part("good", "");
  part("bad", "console.error('the reason'); process.exit(3);");
  // Each says it has started; all but the helper ignore a polite stop.
  const note = `require("node:fs").appendFileSync(${JSON.stringify(join(folder, "pids"))}, process.pid + "\\n");`;
  const hold = `${note} process.on("SIGTERM", () => {}); setInterval(() => {}, 1000);`;
  const start = (body, options) => `require("node:child_process").spawn(process.execPath, ["-e", ${JSON.stringify(body)}], ${JSON.stringify(options)})`;
  // The browser leads its own group. Its helper leaves a child there and goes.
  const browser = `${start(`${start(hold, { stdio: "ignore" })}.unref(); process.exit();`, { stdio: "ignore" })};`;
  const modern = `import { createRequire } from "node:module"; const require = createRequire(import.meta.url);`;
  part("stubborn", `${modern} ${start(hold, { stdio: "inherit" })}; ${start(browser + hold, { stdio: "ignore", detached: true })}; ${hold}`);
  // Leaves cleanly, but forgets its server and a browser that has gone.
  part("untidy", `${modern} ${start(hold, { stdio: "inherit" })}; ${start(`${browser} setTimeout(() => process.exit(), 1000);`, { stdio: "ignore", detached: true })}; setTimeout(() => process.exit(), 1500);`);
  // Gone before the runner first looks, leaving a browser behind.
  part("hasty", `${modern} const child = ${start(hold, { stdio: "ignore", detached: true })}; require("node:fs").writeFileSync(${JSON.stringify(join(folder, "pids"))}, child.pid + "\\n"); process.exit();`);
});
afterEach(() => {
  vi.unstubAllEnvs();
  rmSync(folder, { recursive: true, force: true });
});

it("ends a part that will not stop, names it, and still runs the rest", async () => {
  const said = [];
  const { finished } = runParts({ folder, names: ["stubborn", "good", "bad"], atOnce: 1, timeout: 1500, grace: 100, log: line => said.push(line) });
  await vi.waitFor(() => expect(pids()).toHaveLength(4));
  expect(await finished).toEqual(["stubborn", "bad"]);
  expect(said.join("\n")).toContain("stubborn took longer than 1.5s and was stopped");
  expect(said.join("\n")).toMatch(/passed {2}good/);
  expect(said.join("\n")).toContain("the reason\nbad ended with exit code 3");
  expect(said.at(-1)).toMatch(/^2 of 3 parts failed in .*: stubborn, bad$/);
  await vi.waitFor(() => expect(pids().filter(alive)).toEqual([]));
});

it("stops in time when interrupted, starting nothing more", async () => {
  const said = [];
  const { stop } = runParts({ folder, names: ["stubborn", "good"], atOnce: 1, grace: 100, log: line => said.push(line) });
  await vi.waitFor(() => expect(pids()).toHaveLength(4), { timeout: 4000 });
  expect(await stop()).toEqual(["stubborn"]);
  expect(said.join("\n")).not.toContain("good");
  await vi.waitFor(() => expect(pids().filter(alive)).toEqual([]));
});

it("does not wait on something a part left running", async () => {
  const { finished } = runParts({ folder, names: ["untidy"], every: 100, log: () => {} });
  await vi.waitFor(() => expect(pids()).toHaveLength(2));
  expect(await finished).toEqual([]);
  await vi.waitFor(() => expect(pids().filter(alive)).toEqual([]));
});

it("ends a browser left by a part it never looked at", async () => {
  // ps escapes a tab, so what marks a part can't be a path.
  const odd = join(folder, "a\tb");
  mkdirSync(odd);
  vi.stubEnv("TMPDIR", odd);
  const { finished } = runParts({ folder, names: ["hasty"], every: 60_000, log: () => {} });
  expect(await finished).toEqual([]);
  await vi.waitFor(() => expect(pids().filter(alive)).toEqual([]));
});
