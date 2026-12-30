import { spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const seconds = ms => `${(ms / 1000).toFixed(1)}s`;

/** Ends a part and everything it started. */
function end(child) {
  try { process.kill(-child.pid, "SIGKILL"); } catch { /* nothing left */ }
}

/** Runs each part as its own process, a few at a time. None can hold up the rest. */
export function runParts({ folder, names, atOnce = 3, timeout = 4 * 60_000, grace = 10_000, log = console.log }) {
  const queue = [...names], failed = [], stops = new Set(), began = Date.now();
  const data = mkdtempSync(join(tmpdir(), "hob-run-"));

  const run = name => new Promise(done => {
    const start = Date.now(), output = [];
    let late = false, force;
    const child = spawn(process.execPath, [join(folder, `${name}.mjs`)], { detached: true, stdio: ["ignore", "pipe", "pipe"], env: { ...process.env, HOB_FLOW_DATA: data } });
    // Time to tidy up first, then no choice.
    const stop = () => { child.kill("SIGTERM"); force ??= setTimeout(end, grace, child); };
    const limit = setTimeout(() => { late = true; stop(); }, timeout);
    stops.add(stop);
    for (const stream of [child.stdout, child.stderr]) stream.on("data", chunk => output.push(chunk));
    // Anything left behind would keep the output open.
    child.on("exit", () => end(child));
    child.on("close", (code, signal) => {
      stops.delete(stop);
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
