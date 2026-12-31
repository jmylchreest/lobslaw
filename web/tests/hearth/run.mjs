import { readdirSync } from "node:fs";
import { basename } from "node:path";
import { runParts } from "./runner.mjs";

// node tests/hearth/run.mjs [part ...] runs the named parts, or all of them.
const folder = import.meta.dirname;
const parts = readdirSync(folder).filter(file => file.endsWith(".mjs") && !/^(run|runner|workshop|hobs-roster)\.mjs$|\.test\.mjs$/.test(file)).map(file => basename(file, ".mjs")).sort();
const asked = process.argv.slice(2), unknown = asked.filter(name => !parts.includes(name));
if (unknown.length) {
  console.error(`No part called ${unknown.join(", ")}. Parts: ${parts.join(", ")}`);
  process.exit(2);
}
const { finished, stop } = runParts({ folder, names: asked.length ? [...new Set(asked)] : parts });
for (const signal of ["SIGINT", "SIGTERM"]) process.once(signal, async () => {
  await stop();
  process.exit(130);
});
process.exitCode = (await finished).length ? 1 : 0;
