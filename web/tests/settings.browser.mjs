import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { chromium } from "playwright";

const port = 4181;
const origin = `http://127.0.0.1:${port}`;
const server = spawn(process.execPath, ["node_modules/vite/bin/vite.js", "preview", "--host", "127.0.0.1", "--port", String(port), "--strictPort"], { stdio: "pipe" });
let browser;
let page;
try {
  for (let attempt = 0; ; attempt++) {
    try { if ((await fetch(origin)).ok) break; } catch { /* startup */ }
    if (attempt >= 100 || server.exitCode !== null) throw new Error("preview did not start");
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN || undefined, args: ["--no-sandbox"] });
  page = await browser.newPage();
  page.setDefaultTimeout(15000);
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));

  const keyTools = "compute.limits.max_tool_calls_per_turn";
  const keyTail = "compute.context.tail_tokens";
  let writer = true;
  let revision = 7;
  let rows;
  const writes = [];
  let raceNext = false;
  let failNext;
  const fresh = () => [
    { key: keyTools, tier: 1, kind: "int", set: true, value: 0, source: "file", min: 1, max: 500, default: 30, file_value: 0, zero_means: "unlimited", can_write: writer },
    { key: keyTail, tier: 1, kind: "int", set: true, value: 4000, source: "file", min: 1, max: 1000000, default: 4000, file_value: 4000, can_write: writer },
    { key: "gateway.http.port", tier: 3, kind: "int", set: true, source: "file", ...(writer ? { value: 8080, toml: "[gateway.http]\nport = 8080" } : {}) },
    { key: "gateway.telegram.token_ref", tier: 3, kind: "string", secret: true, set: true, source: "file" },
  ];
  const handle = async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname;
    const method = request.method();
    let json = {};
    if (path === "/v1/session") json = { user_id: "user:james" };
    else if (path === "/v1/capabilities") json = { compute: { available: true }, "compute-teams": { enabled: true }, "ui-web": { enabled: true }, hearth: true };
    else if (path === "/v1/hearth") json = { artifacts: [], deliveries: [], schedules: [], monitors: [], jobs: [], last: "", prefs: { timezone: "UTC" } };
    else if (path === "/v1/bots") json = { bots: [] };
    else if (path === "/v1/groups") json = { groups: [] };
    else if (path === "/v1/task-approvals") json = { records: [] };
    else if (path === "/v1/activity") json = { items: [] };
    else if (path === "/v1/github") json = { connected: false, pending: false };
    else if (path === "/v1/uploads") json = { enabled: false, max_bytes: 33554432, max_files: 16, media_types: [] };
    else if (path === "/v1/settings" && method === "GET") json = { revision, can_write: writer, settings: rows };
    else if (path.startsWith("/v1/settings/")) {
      const key = decodeURIComponent(path.slice("/v1/settings/".length));
      const row = rows.find((r) => r.key === key);
      if (failNext) { const status = failNext; failNext = undefined; await route.fulfill({ status, headers: status === 503 ? { "Retry-After": "2" } : {}, json: { error: status === 400 ? "settings: value out of bounds: compute.context.tail_tokens must exceed compute.context.compact_max_summary_tokens (600)" : "settings: the cluster is not ready, retry" } }); return; }
      if (raceNext) {
        raceNext = false;
        rows = rows.map((r) => r.key === key ? { ...r, value: 99, source: "stored", updated_by: "user:sam", updated_at: "2026-12-17T10:05:00Z" } : r);
        revision++;
        await route.fulfill({ status: 409, json: { error: "settings changed; reload and try again" } }); return;
      }
      if (method === "PUT") {
        const body = request.postDataJSON();
        writes.push({ method, key, ...body });
        assert.equal(body.revision, revision);
        const before = row.value;
        revision++;
        rows = rows.map((r) => r.key === key ? { ...r, value: body.value, source: "stored", updated_by: "user:james", updated_at: "2026-12-17T10:00:00Z" } : r);
        json = { key, revision, before, after: body.value, source: "stored" };
      } else {
        writes.push({ method, key, revision: Number(url.searchParams.get("revision")) });
        assert.equal(Number(url.searchParams.get("revision")), revision);
        const before = row.value;
        revision++;
        rows = rows.map((r) => r.key === key ? { ...r, value: r.file_value, source: "file", updated_by: undefined, updated_at: undefined } : r);
        json = { key, revision, before, after: row.file_value, source: "file" };
      }
    } else throw new Error(`unexpected request ${method} ${path}`);
    await route.fulfill({ json });
  };
  await page.route("**/v1/**", handle);

  await page.setViewportSize({ width: 1280, height: 900 });
  rows = fresh();
  await page.goto(`${origin}/settings/delivery`);
  await page.getByRole("heading", { name: "Settings", exact: true }).waitFor();

  // Zero tool-call cap reads as Unlimited, never 0.
  const toolsRow = page.getByRole("form", { name: "Tool calls in one turn" });
  const tailRow = page.getByRole("form", { name: "Recent chat to reread, in tokens" });
  const inRow = (row) => row.evaluate((form) => form.contains(document.activeElement));
  assert.equal(await toolsRow.getByRole("spinbutton").inputValue(), "");
  assert.equal(await toolsRow.getByRole("spinbutton").getAttribute("placeholder"), "Unlimited");
  assert.equal(await toolsRow.getByRole("button").count(), 0);

  // Change: PUT carries the revision from the last GET; the page then shows the stored value, who and a reset.
  await toolsRow.getByRole("spinbutton").fill("25");
  await toolsRow.getByRole("button", { name: "Save" }).click();
  await toolsRow.getByText("Saved. New turns will use it.").waitFor();
  assert.deepEqual(writes.at(-1), { method: "PUT", key: keyTools, value: 25, revision: 7 });
  assert.equal(await toolsRow.getByRole("spinbutton").inputValue(), "25");
  await toolsRow.getByText("Changed by user:james").waitFor();

  // Inline 400 keeps what was typed.
  failNext = 400;
  await tailRow.getByRole("spinbutton").fill("300");
  await tailRow.getByRole("button", { name: "Save" }).click();
  const bad = tailRow.getByRole("alert").filter({ hasText: "must exceed compute.context.compact_max_summary_tokens" });
  await bad.waitFor();
  assert.equal((await bad.innerText()).startsWith("Compute.context.tail_tokens must exceed"), true, "Go prefix was not stripped");
  assert.ok(await inRow(tailRow), "focus left the row after a refused save");
  assert.equal(await tailRow.getByRole("spinbutton").inputValue(), "300");

  // 503 gets a retry hint.
  failNext = 503;
  await tailRow.getByRole("button", { name: "Save" }).click();
  await tailRow.getByRole("alert").filter({ hasText: /^The cluster is not ready\. Try again in a moment\.$/ }).waitFor();
  assert.ok(await inRow(tailRow), "focus left the row after a 503");

  // Conflict: someone else saved first, so the page reloads to their value and says so.
  raceNext = true;
  await tailRow.getByRole("spinbutton").fill("5000");
  await tailRow.getByRole("button", { name: "Save" }).click();
  await tailRow.getByRole("alert").filter({ hasText: "Someone else changed this first" }).waitFor();
  assert.equal(await tailRow.getByRole("spinbutton").inputValue(), "99");
  assert.ok(await inRow(tailRow), "focus left the row after a conflict");
  await tailRow.getByText("Changed by user:sam").waitFor();
  // The next save uses the new revision and goes through.
  await tailRow.getByRole("spinbutton").fill("5000");
  await tailRow.getByRole("button", { name: "Save" }).click();
  await tailRow.getByText("Saved. New turns will use it.").waitFor();
  assert.equal(writes.at(-1).value, 5000);
  assert.ok(await inRow(tailRow), "focus left the row after a save");

  // Reset returns to the file value.
  await tailRow.getByRole("button", { name: "Use file value" }).click();
  await tailRow.getByText("Back to the config.toml value.").waitFor();
  assert.deepEqual(writes.at(-1), { method: "DELETE", key: keyTail, revision: writes.at(-1).revision });
  assert.equal(await tailRow.getByRole("spinbutton").inputValue(), "4000");
  assert.equal(await tailRow.getByRole("button", { name: "Use file value" }).count(), 0);
  assert.ok(await inRow(tailRow), "focus left the row after a reset");

  // A writer sees TOML with a copy button; secrets are hidden.
  await page.getByRole("link", { name: "System settings →" }).click();
  await page.waitForURL(`${origin}/settings/system`);
  await page.getByRole("heading", { name: "System settings", exact: true }).waitFor();
  const toml = page.locator(".hb-file-toml code").first();
  await toml.waitFor();
  assert.equal(await toml.evaluate((el) => getComputedStyle(el).whiteSpace), "pre-wrap");
  assert.ok(await toml.evaluate((el) => el.getBoundingClientRect().height > 1.5 * parseFloat(getComputedStyle(el).lineHeight)), "TOML collapsed onto one line");
  await page.getByRole("button", { name: "Copy TOML for gateway.http.port" }).waitFor();
  await page.getByRole("listitem").filter({ hasText: "gateway.telegram.token_ref" }).getByText("Hidden", { exact: true }).waitFor();

  // Read-only view: no inputs or buttons, no TOML, and it says why.
  writer = false;
  rows = fresh();
  await page.goto(`${origin}/settings/delivery`);
  await page.getByText("You can see these limits but not change them.").waitFor();
  assert.equal(await page.locator("form.hb-limit :is(input, button)").count(), 0);
  await page.goto(`${origin}/settings/system`);
  await page.getByText("gateway.http.port").waitFor();
  assert.equal(await page.getByText("port = 8080").count(), 0);
  assert.equal(await page.getByRole("button", { name: /Copy TOML/ }).count(), 0);

  // Phone width: nothing overflows sideways, and the writer controls stay reachable.
  for (const canWrite of [false, true]) {
    writer = canWrite;
    rows = fresh();
    await page.setViewportSize({ width: 360, height: 760 });
    for (const path of ["/settings/system", "/settings/delivery"]) {
      await page.goto(`${origin}${path}`);
      await page.getByRole("heading", { level: 1 }).waitFor();
      await page.getByText(path === "/settings/system" ? "gateway.http.port" : "Tool calls in one turn").waitFor();
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      assert.ok(overflow <= 0, `${path} overflowed by ${overflow}px on a phone (writer=${canWrite})`);
    }
    if (canWrite) {
      const row = page.getByRole("form", { name: "Tool calls in one turn" });
      await row.getByRole("spinbutton").fill("12");
      const save = await row.getByRole("button", { name: "Save" }).boundingBox();
      assert.ok(save && save.x >= 0 && save.x + save.width <= 360 && save.height >= 44, "Save is clipped or too small on a phone");
    }
  }
  // Touch phone: every control reaches 44px, counting the overhang that the pseudo-elements add.
  const touch = await browser.newContext({ viewport: { width: 390, height: 800 }, hasTouch: true, isMobile: true });
  const phone = await touch.newPage();
  phone.on("pageerror", (error) => errors.push(error.message));
  await phone.route("**/v1/**", handle);
  writer = true;
  rows = fresh();
  await phone.goto(`${origin}/settings/system`);
  await phone.getByText("gateway.http.port").waitFor();
  assert.equal(await phone.evaluate(() => matchMedia("(pointer: coarse)").matches), true);
  const reach = (locator, name) => locator.evaluate((el, name) => {
    el.scrollIntoView({ block: "center" });
    const r = el.getBoundingClientRect();
    const hit = (y) => { const t = document.elementFromPoint(r.left + r.width / 2, y); return !!t && (t === el || el.contains(t)); };
    let top = r.top, bottom = r.bottom;
    while (hit(top - 1)) top--;
    while (hit(bottom + 1)) bottom++;
    return { name, height: bottom - top };
  }, name);
  const targets = [
    await reach(phone.getByRole("link", { name: "Back to Settings" }), "back link"),
    await reach(phone.getByRole("button", { name: "Copy TOML for gateway.http.port" }), "copy"),
  ];
  await phone.goto(`${origin}/settings/delivery`);
  const first = phone.getByRole("form", { name: "Tool calls in one turn" });
  await first.getByRole("spinbutton").fill("12");
  targets.push(await reach(first.getByRole("spinbutton"), "number input"), await reach(first.getByRole("button", { name: "Save" }), "save"));
  for (const t of targets) assert.ok(t.height >= 43.5, `${t.name} touch target is ${t.height}px tall`);
  await touch.close();
  assert.deepEqual(errors, []);
  console.log("Browser settings: change, 400, 503, conflict reload, reset, unlimited, TOML copy, read-only view and phone width passed.");
} catch (error) {
  if (page && !page.isClosed()) console.error(await page.locator("body").innerText());
  throw error;
} finally {
  await browser?.close();
  server.kill("SIGTERM");
  if (server.exitCode === null) await once(server, "exit");
}
