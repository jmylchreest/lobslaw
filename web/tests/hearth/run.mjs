import { readdirSync } from "node:fs";
import { basename } from "node:path";
import { runParts } from "./runner.mjs";

// node tests/hearth/run.mjs [part ...] runs the named parts, or all of them. SHARE=1/2 runs one half of them.
const folder = import.meta.dirname;
const parts = readdirSync(folder).filter(file => file.endsWith(".mjs") && !/^(run|runner|workshop)\.mjs$|\.test\.mjs$/.test(file)).map(file => basename(file, ".mjs")).sort();
const share = process.env.SHARE && (/^([1-9])\/([1-9])$/.exec(process.env.SHARE) ?? []).slice(1).map(Number);
if (share && !(share[0] <= share[1])) {
  console.error(`SHARE must look like 1/2, not ${process.env.SHARE}`);
  process.exit(2);
}
const asked = process.argv.slice(2), unknown = asked.filter(name => !parts.includes(name));
if (unknown.length) {
  console.error(`No part called ${unknown.join(", ")}. Parts: ${parts.join(", ")}`);
  process.exit(2);
}
const names = asked.length ? [...new Set(asked)] : parts;
const { finished, stop } = runParts({ folder, names: share ? names.filter((_, at) => at % share[1] === share[0] - 1) : names });
for (const signal of ["SIGINT", "SIGTERM"]) process.once(signal, async () => {
  await stop();
  process.exit(130);
});
process.exitCode = (await finished).length ? 1 : 0;
