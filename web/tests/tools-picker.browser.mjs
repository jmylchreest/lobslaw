import assert from "node:assert/strict";
import { createServer } from "node:http";
import { readFile } from "node:fs/promises";
import { chromium } from "playwright";

const dist = new URL("../../internal/gateway/ui/dist/", import.meta.url);
const catalogue = [
  { name: "skill_view", description: "Read a skill" },
  { name: "notify", description: "Send a message" },
  { name: "tidy-notes", description: "How to tidy notes", kind: "prose_skill" },
];
let bots = [{ id: "chief", display_name: "Chief", group_id: "crew", description: "A helpful teammate", instructions: "Help the team",
  enabled: true, is_coordinator: true, tools: ["removed-guide"], may_message: [], revision: 1 }];
const groups = [{ id: "crew", name: "Crew", bots: 1, is_default: true }];
const saves = [];
const unexpected = [];
const server = createServer(async (req, res) => {
  const path = decodeURIComponent(new URL(req.url, "http://localhost").pathname);
  if (path.startsWith("/v1/")) {
    let body = "";
    for await (const chunk of req) body += chunk;
    const input = body ? JSON.parse(body) : {};
    const respond = (json, status = 200) => { res.writeHead(status, { "Content-Type": "application/json", "Cache-Control": "no-store" }); res.end(JSON.stringify(json)); };
    if (path === "/v1/session") return respond({ user_id: "alice" });
    if (path === "/v1/uploads") return respond({ enabled: false, max_bytes: 33554432, max_files: 16, media_types: [] });
    if (path === "/v1/capabilities") return respond({ compute: { available: true }, "compute-teams": { enabled: true }, "ui-web": { enabled: true } });
    if (path === "/v1/groups") return respond({ groups });
    if (path === "/v1/activity") return respond({ items: [] });
    if (path === "/v1/learned-reviews") return respond({ reviews: [] });
    if (path === "/v1/task-approvals") return respond({ records: [] });
    if (path === "/v1/chat-turns") return respond({ turn: null });
    if (path === "/v1/tools") return respond({ tools: catalogue });
    if (path.startsWith("/v1/sessions/")) return respond({ messages: [] });
    if (path === "/v1/bots") return respond({ bots });
    const match = path.match(/^\/v1\/bots\/([^/]+)(?:\/(inbox|sessions|routines|memory))?$/);
    if (match) {
      if (match[2] === "inbox") return respond({ items: [] });
      if (match[2] === "sessions") return respond({ sessions: [] });
      if (match[2] === "routines") return respond({ routines: [] });
      if (match[2] === "memory") return respond({ records: [], total: 0 });
      if (req.method === "PATCH") {
        saves.push(input);
        bots = bots.map((entry) => entry.id === match[1] ? { ...entry, ...input, revision: entry.revision + 1 } : entry);
      }
      return respond(bots.find((entry) => entry.id === match[1]));
    }
    unexpected.push(`${req.method} ${path}`);
    return respond({ error: "Unexpected test request" }, 404);
  }
  try {
    const file = path.includes(".") ? path.slice(1) : "index.html";
    const types = { js: "text/javascript", css: "text/css", html: "text/html", png: "image/png", ico: "image/x-icon", webmanifest: "application/manifest+json" };
    res.writeHead(200, { "Content-Type": types[file.split(".").at(-1)] || "application/octet-stream" });
    res.end(await readFile(new URL(file, dist)));
  } catch { res.writeHead(404); res.end(); }
});
await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
const origin = `http://127.0.0.1:${server.address().port}`;
let browser;
let page;
try {
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN || "/usr/bin/google-chrome", args: ["--no-sandbox"] });
  page = await browser.newPage({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block" });
  page.setDefaultTimeout(15000);
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));

  const openTools = async () => {
    await page.goto(`${origin}/bots/chief`);
    await page.getByRole("button", { name: "Settings", exact: true }).click();
    return page.getByRole("combobox", { name: "Tools", exact: true });
  };
  let tools = await openTools();
  await page.getByText("removed-guide is not installed on this node.").waitFor();
  assert.equal(await page.locator(".ms-chip.ms-missing").count(), 1, "saved name missing from the catalogue was not flagged");

  await tools.fill("tidy");
  await page.getByRole("option", { name: /tidy-notes/ }).click();
  await page.getByText("tidy-notes can only be read once skill_view is named in this list.").waitFor();
  await tools.fill("skill_view");
  await page.getByRole("option", { name: /Skill view/ }).click();
  assert.equal(await page.getByText("can only be read once skill_view").count(), 0, "hint stayed after skill_view was chosen");
  await page.locator(".ms-chip", { hasText: "tidy-notes" }).locator(".ms-tag", { hasText: "Guide" }).waitFor();

  await page.getByRole("button", { name: "Save", exact: true }).click();
  await page.getByRole("button", { name: "Saved", exact: true }).waitFor();
  assert.deepEqual(saves.at(-1).tools, ["removed-guide", "tidy-notes", "skill_view"], "save dropped a selection or the unavailable name");

  tools = await openTools();
  await page.locator(".ms-chip", { hasText: "tidy-notes" }).waitFor();
  await page.locator(".ms-chip", { hasText: "Skill view" }).waitFor();
  await page.locator(".ms-chip.ms-missing", { hasText: "removed-guide" }).waitFor();
  assert.deepEqual(unexpected, []);
  assert.deepEqual(errors, []);
  console.log("Tools picker: guides badged, skill_view hint, selection kept across save and reload, unavailable names preserved");
} catch (error) {
  if (page && !page.isClosed()) console.error(await page.locator("body").innerText());
  throw error;
} finally {
  await browser?.close();
  await new Promise((resolve) => server.close(resolve));
}
