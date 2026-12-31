import { execFileSync, spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { mkdtempSync, readdirSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const seconds = ms => `${(ms / 1000).toFixed(1)}s`;

const kill = pid => { try { process.kill(pid, "SIGKILL"); } catch { /* already gone */ } };

const linux = process.platform === "linux";
const ps = (...args) => execFileSync("ps", ["-A", ...args], { encoding: "utf8", maxBuffer: 2 ** 28 }).trim().split("\n").map(line => line.trim());
/** Linux images may lack ps, so each process is read from /proc. */
const proc = read => readdirSync("/proc").filter(name => /^\d+$/.test(name)).flatMap(name => {
  try { return [read(name)]; } catch { return []; }
});

/** Every process with its parent and group. */
function processes() {
  const rows = linux ? proc(id => {
    const stat = readFileSync(`/proc/${id}/stat`, "utf8");
    return [id, ...stat.slice(stat.lastIndexOf(")") + 2).split(" ").slice(1, 3)];
  }) : ps("-o", "pid=,ppid=,pgid=").map(line => line.split(/\s+/));
  return rows.map(row => row.map(Number)).map(([id, parent, group]) => ({ id, parent, group }));
}

/** Processes started by this part, whoever their parent is now. */
function given(part) {
  const mark = `HOB_PART=${part}`;
  const rows = linux ? proc(id => [id, readFileSync(`/proc/${id}/environ`, "utf8").split("\0").includes(mark)])
    : ps("-E", "-ww", "-o", "pid=,command=").map(line => [line.split(" ", 1)[0], `${line} `.includes(` ${mark} `)]);
  return new Set(rows.filter(([, marked]) => marked).map(([id]) => Number(id)));
}

/** Follows all that a part starts. Its browser leads a group of its own, and helpers outlive their parents. */
function follow(child, part) {
  const groups = new Set([child.pid]);
  const look = () => {
    const all = processes(), own = all.find(({ id }) => id === process.pid)?.group, family = new Set();
    for (let before = -1; before < family.size;) {
      before = family.size;
      for (const { id, parent, group } of all) {
        if (group === own || !(groups.has(group) || family.has(parent))) continue;
        family.add(id);
        groups.add(group);
      }
    }
    // The number of an empty group can be used again.
    for (const group of groups) if (!all.some(each => each.group === group)) groups.delete(group);
    return family;
  };
  const end = () => {
    const marked = given(part);
    for (const { id, group } of processes()) if (marked.has(id)) groups.add(group);
    look().forEach(kill);
  };
  return { look, end };
}

/** Runs each part as its own process, a few at a time. None can hold up the rest. */
export function runParts({ folder, names, atOnce = 3, timeout = 4 * 60_000, grace = 10_000, every = 1_000, log = console.log }) {
  if (!linux && process.platform !== "darwin") throw new Error("The browser walkthrough runs on Linux and macOS only.");
  const queue = [...names], failed = [], stops = new Set(), began = Date.now();
  const data = mkdtempSync(join(tmpdir(), "hob-run-"));

  const run = name => new Promise(done => {
    const start = Date.now(), output = [], part = randomUUID();
    let late = false, force;
    const child = spawn(process.execPath, [join(folder, `${name}.mjs`)], { detached: true, stdio: ["ignore", "pipe", "pipe"], env: { ...process.env, HOB_FLOW_DATA: data, HOB_PART: part } });
    const { look, end } = follow(child, part), looking = setInterval(look, every);
    // Time to tidy up first, then no choice.
    const stop = () => { child.kill("SIGTERM"); force ??= setTimeout(end, grace); };
    const limit = setTimeout(() => { late = true; stop(); }, timeout);
    stops.add(stop);
    for (const stream of [child.stdout, child.stderr]) stream.on("data", chunk => output.push(chunk));
    // Anything left behind would keep the output open.
    child.on("exit", end);
    child.on("close", (code, signal) => {
      stops.delete(stop);
      clearInterval(looking);
      clearTimeout(limit);
      clearTimeout(force);
      const passed = code === 0 && !late;
      log(`${passed ? "passed" : "FAILED"}  ${name.padEnd(16)} ${seconds(Date.now() - start)}`);
      if (!passed) {
        failed.push(name);
        log(`${Buffer.concat(output)}${name} ${late ? `took longer than ${seconds(timeout)} and was stopped` : `ended with ${signal ?? `exit code ${code}`}`}\n`);
      }
      done();
    });
  });

  const work = async () => { while (queue.length) await run(queue.shift()); };
  const finished = Promise.all(Array.from({ length: atOnce }, work)).then(() => {
    rmSync(data, { recursive: true, force: true, maxRetries: 5, retryDelay: 50 });
    log(failed.length ? `${failed.length} of ${names.length} parts failed in ${seconds(Date.now() - began)}: ${failed.join(", ")}` : `All ${names.length} parts passed in ${seconds(Date.now() - began)}`);
    return failed;
  });
  return { finished, stop() { queue.length = 0; for (const stop of stops) stop(); return finished; } };
}
