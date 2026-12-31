import { spawnSync } from "node:child_process";
import { cpSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, beforeAll, expect, it } from "vitest";

const names = ["add", "chat", "home", "jobs", "look", "phone", "search"];
let folder;
beforeAll(() => {
  folder = mkdtempSync(join(tmpdir(), "hob-shares-"));
  for (const file of ["run.mjs", "runner.mjs"]) cpSync(join(import.meta.dirname, file), join(folder, file));
  for (const name of names) writeFileSync(join(folder, `${name}.mjs`), "");
});
afterAll(() => rmSync(folder, { recursive: true, force: true }));

const run = (SHARE, ...asked) => {
  const { status, stdout, stderr } = spawnSync(process.execPath, [join(folder, "run.mjs"), ...asked], { env: { ...process.env, SHARE }, encoding: "utf8" });
  return { status, stderr, ran: [...stdout.matchAll(/^passed +(\S+)/gm)].map(([, name]) => name).sort() };
};

it("runs every part when no share is asked for", () => {
  expect(run("")).toMatchObject({ status: 0, ran: names });
});

it.each([2, 3])("splits the parts %i ways, each run exactly once", count => {
  const shares = Array.from({ length: count }, (_, at) => run(`${at + 1}/${count}`));
  for (const { status, ran } of shares) {
    expect(status).toBe(0);
    expect(ran.length).toBeGreaterThan(0);
  }
  expect(shares.flatMap(({ ran }) => ran).sort()).toEqual(names);
});

it("splits only the parts asked for", () => {
  expect([run("1/2", "home", "chat").ran, run("2/2", "home", "chat").ran]).toEqual([["home"], ["chat"]]);
});

it.each(["0/2", "3/2", "2", "x", "1/2/3", "-1/2", "9007199254740993/9007199254740992"])("refuses the share %s", share => {
  const { status, stderr, ran } = run(share);
  expect({ status, ran }).toEqual({ status: 2, ran: [] });
  expect(stderr).toContain(`not ${share}`);
});
