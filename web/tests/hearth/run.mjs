import { spawn } from "node:child_process";
import { readdirSync } from "node:fs";
import { basename, join } from "node:path";

// node tests/hearth/run.mjs [part ...] runs the named parts, or all of them.
const folder = import.meta.dirname, atOnce = 3, timeout = 4 * 60_000;
const parts = readdirSync(folder).filter(file => file.endsWith(".mjs") && !["run.mjs", "workshop.mjs", "hobs-roster.mjs"].includes(file)).map(file => basename(file, ".mjs")).sort();
const asked = process.argv.slice(2), unknown = asked.filter(name => !parts.includes(name));
if (unknown.length) {
  console.error(`No part called ${unknown.join(", ")}. Parts: ${parts.join(", ")}`);
  process.exit(2);
}
const queue = asked.length ? [...new Set(asked)] : parts;
const total = queue.length, failed = [], running = new Set(), began = Date.now();
const since = start => `${((Date.now() - start) / 1000).toFixed(1)}s`;

const run = name => new Promise(done => {
  const start = Date.now(), output = [];
  const child = spawn(process.execPath, [join(folder, `${name}.mjs`)], { timeout, stdio: ["ignore", "pipe", "pipe"] });
  running.add(child);
  for (const stream of [child.stdout, child.stderr]) stream.on("data", chunk => output.push(chunk));
  child.on("close", (code, signal) => {
    running.delete(child);
    console.log(`${code === 0 ? "passed" : "FAILED"}  ${name.padEnd(16)} ${since(start)}`);
    if (code !== 0) {
      failed.push(name);
      console.log(`${Buffer.concat(output)}${name} ended with ${signal ?? `exit code ${code}`}\n`);
    }
    done();
  });
});

for (const signal of ["SIGINT", "SIGTERM"]) process.once(signal, async () => {
  queue.length = 0;
  await Promise.all([...running].map(child => new Promise(done => { child.on("close", done); child.kill("SIGTERM"); })));
  process.exit(130);
});

await Promise.all(Array.from({ length: atOnce }, async () => { while (queue.length) await run(queue.shift()); }));
console.log(failed.length ? `${failed.length} of ${total} parts failed in ${since(began)}: ${failed.join(", ")}` : `All ${total} parts passed in ${since(began)}`);
process.exitCode = failed.length ? 1 : 0;
