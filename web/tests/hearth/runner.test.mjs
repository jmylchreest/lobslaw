import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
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
  // Ignores a polite stop, as do its server and its browser, which leads its own group.
  part("stubborn", `
    import { spawn } from "node:child_process";
    import { writeFileSync } from "node:fs";
    process.on("SIGTERM", () => {});
    const hold = ["-e", "process.on('SIGTERM', () => {}); setInterval(() => {}, 1000)"];
    const server = spawn(process.execPath, hold, { stdio: "inherit" }), browser = spawn(process.execPath, hold, { stdio: "ignore", detached: true });
    writeFileSync(${JSON.stringify(join(folder, "pids"))}, [process.pid, server.pid, browser.pid].join("\\n"));
    setInterval(() => {}, 1000);
  `);
  // Leaves cleanly but forgets its server.
  part("untidy", `
    import { spawn } from "node:child_process";
    import { writeFileSync } from "node:fs";
    const server = spawn(process.execPath, ["-e", "setInterval(() => {}, 1000)"], { stdio: "inherit" });
    writeFileSync(${JSON.stringify(join(folder, "pids"))}, String(server.pid));
    process.exit(0);
  `);
});
afterEach(() => rmSync(folder, { recursive: true, force: true }));

it("ends a part that will not stop, names it, and still runs the rest", async () => {
  const said = [];
  const { finished } = runParts({ folder, names: ["stubborn", "good", "bad"], atOnce: 1, timeout: 1500, grace: 100, log: line => said.push(line) });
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
  await vi.waitFor(() => expect(pids()).toHaveLength(3), { timeout: 5000 });
  expect(await stop()).toEqual(["stubborn"]);
  expect(said.join("\n")).not.toContain("good");
  await vi.waitFor(() => expect(pids().filter(alive)).toEqual([]));
});

it("does not wait on something a part left running", async () => {
  const { finished } = runParts({ folder, names: ["untidy"], log: () => {} });
  expect(await finished).toEqual([]);
  await vi.waitFor(() => expect(pids().filter(alive)).toEqual([]));
});
