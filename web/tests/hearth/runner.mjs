import { execFileSync, spawn } from "node:child_process";
import { mkdtempSync, readdirSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const seconds = ms => `${(ms / 1000).toFixed(1)}s`;

const kill = pid => { try { process.kill(pid, "SIGKILL"); } catch { /* already gone */ } };

/** Every process with its parent and group. Linux images may lack ps. */
function processes() {
  const row = (id, parent, group) => ({ id: Number(id), parent: Number(parent), group: Number(group) });
  if (process.platform !== "linux") return execFileSync("ps", ["-A", "-o", "pid=,ppid=,pgid="], { encoding: "utf8" }).trim().split("\n").map(line => row(...line.trim().split(/\s+/)));
  return readdirSync("/proc").filter(name => /^\d+$/.test(name)).flatMap(name => {
    try {
      const stat = readFileSync(`/proc/${name}/stat`, "utf8");
      return [row(name, ...stat.slice(stat.lastIndexOf(")") + 2).split(" ").slice(1, 3))];
    } catch { return []; }
  });
}

/** Whether a process was given this folder when it started. Linux only. */
function given(id, data) {
  try { return readFileSync(`/proc/${id}/environ`, "utf8").split("\0").includes(`HOB_FLOW_DATA=${data}`); } catch { return false; }
}

/** Follows all that a part starts. Its browser leads a group of its own, and helpers outlive their parents. */
function follow(child, data) {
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
    for (const { id, group } of processes()) if (given(id, data)) groups.add(group);
    look().forEach(kill);
  };
  return { look, end };
}

/** Runs each part as its own process, a few at a time. None can hold up the rest. */
export function runParts({ folder, names, atOnce = 3, timeout = 4 * 60_000, grace = 10_000, every = 1_000, log = console.log }) {
  const queue = [...names], failed = [], stops = new Set(), began = Date.now();
  const data = mkdtempSync(join(tmpdir(), "hob-run-"));

  const run = name => new Promise(done => {
    const start = Date.now(), output = [], mine = mkdtempSync(join(data, `${name}-`));
    let late = false, force;
    const child = spawn(process.execPath, [join(folder, `${name}.mjs`)], { detached: true, stdio: ["ignore", "pipe", "pipe"], env: { ...process.env, HOB_FLOW_DATA: mine } });
    const { look, end } = follow(child, mine), looking = setInterval(look, every);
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
