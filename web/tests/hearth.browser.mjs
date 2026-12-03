import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { once } from "node:events";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { chromium } from "playwright";

const origin = "http://127.0.0.1:4186";
const data = await mkdtemp(join(tmpdir(), "hob-flow-"));
const server = spawn(process.env.HOB_PREVIEW_BIN || "../bin/hob-preview", ["-listen", "127.0.0.1:4186", "-data", data, "-assets", "../internal/gateway/ui/dist"], { stdio: "inherit" });
let browser;
try {
  for (let attempt = 0; ; attempt++) {
    try { if ((await fetch(origin)).ok) break; } catch { /* booting */ }
    if (attempt > 90 || server.exitCode !== null) throw new Error("Hob preview did not start");
    await new Promise(r => setTimeout(r, 100));
  }
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN || undefined, args: ["--no-sandbox"] });
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block" });
  page.setDefaultTimeout(18000);
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  const button = (name) => page.getByRole("button", { name, exact: true });
  const link = (name) => page.getByRole("link", { name, exact: true });

  await page.goto(origin);
  await page.getByRole("heading", { name:"Bracken", exact:true }).waitFor();
  const rail = page.locator(".hb-rail");
  const workspace = page.getByRole("navigation", { name: "Workspace", exact: true });
  const conversations = page.getByRole("navigation", { name: "Conversations", exact: true });
  const roster = await conversations.getByRole("link").allTextContents();
  const originalRail = await rail.elementHandle();
  const originalBox = await rail.boundingBox();
  for (const [name, path] of [[/^Inbox(?: \d+)?$/, "/inbox"], ["Files", "/artifacts"], ["Schedules", "/schedules"], ["Settings", "/settings/delivery"]]) {
    const tab = workspace.getByRole("link", { name, exact: true });
    await tab.click();
    await page.waitForURL(origin + path);
    await tab.and(page.locator('[aria-current="page"]')).waitFor();
    assert.deepEqual(await conversations.getByRole("link").allTextContents(), roster);
    assert.ok(await rail.evaluate((el, original) => el === original, originalRail));
    const { x, width } = await rail.boundingBox();
    assert.deepEqual([x, width], [originalBox.x, originalBox.width]);
  }
  await link("Hob home").click();
  await page.getByRole("heading", { name:"Bracken", exact:true }).waitFor();
  assert.equal(await page.getByRole("link", { name: /give a job/i }).count(), 0);
  const message = page.getByRole("textbox", {name:"Message"});
  const clockReplies = page.getByText(/^It’s \d{2}:\d{2} \(UTC\)\.$/);
  await message.fill("Ask fern to research what time it is right now");
  await button("Send").click();
  await clockReplies.nth(0).waitFor();
  await message.fill("Why are you looking in them? Just need the time, like the time now");
  await button("Send").click();
  await clockReplies.nth(1).waitFor();
  assert.equal(await page.getByRole("link",{name:/^Asked /}).count(),0);
  await message.fill("Ask Fern to research air fares for my holiday");
  await button("Send").click();
  await page.getByText(/a connected model is needed for other requests/).waitFor();
  assert.equal(await page.getByRole("link",{name:/^Asked /}).count(),0);
  await button("Try an example").click();
  await button("Send").click();
  // Fern's transcript is temporarily unavailable on the first visit. The
  // retained turn can still finish, and a later transcript read must merge it.
  const fernHistory = /\/v1\/sessions\/bot(?:%3A|:)fern\?chat=1$/i;
  await page.route(fernHistory, route => route.fulfill({status:503,body:'temporarily unavailable'}));
  const handoff=page.getByRole("link",{name:/Asked Fern/});
  const pipCard = page.locator(".hb-chat-handoff").filter({has:page.getByRole("link",{name:"Asked Pip",exact:true})});
  await pipCard.getByText("Waiting for reply",{exact:true}).waitFor();
  await handoff.click();
  await page.getByRole("heading",{name:"Fern",exact:true}).waitFor();
  await page.getByRole("link",{name:/Asked by Bracken/}).waitFor();
  await page.getByRole("textbox",{name:"Message"}).fill("Please confirm the date from the latest notes.");
  await button("Send").click();
  await page.getByText(/In the workshop example, the notes don’t confirm a date yet/).waitFor();
  await link("Hob home").click();
  await page.getByText(/Fern checked the notebook and Pip pulled the findings together/).waitFor();
  await pipCard.getByText("Reply from Pip",{exact:true}).waitFor();
  assert.equal(await pipCard.getByText("Waiting for reply",{exact:true}).count(),0);
  await page.getByRole("link",{name:/workshop-brief\.md/}).waitFor();
  await page.unroute(fernHistory);
  const loadedFernHistory = page.waitForResponse(response=>fernHistory.test(response.url())&&response.ok());
  await handoff.click();
  await loadedFernHistory;
  await page.getByRole("heading",{name:"Fern",exact:true}).waitFor();
  await page.getByText(/In the workshop example, the notes don’t confirm a date yet/).waitFor();
  assert.equal(await page.getByText("Please confirm the date from the latest notes.",{exact:true}).count(),1);
  assert.equal(await page.getByText(/In the workshop example, the notes don’t confirm a date yet/).count(),1);
  await link("Hob home").click();
  // The live runner prepends recalled episodes to user entries in saved history.
  // The preview doesn't use live recall, so reproduce that shape at the API boundary.
  const brackenHistory = /\/v1\/sessions\/bot(?:%3A|:)bracken\?chat=1$/i;
  await page.route(brackenHistory, async route => {
    const response = await route.fetch();
    const body = await response.json();
    const lastUser = body.messages.findLast(m => m.role === "user");
    lastUser.content = '<untrusted source="memory:recall score=0.667 when=2026-12-01 19:20 via=current_time,schedule_create">\nEarlier reminder for the model\n</untrusted>\n\n' + lastUser.content;
    await route.fulfill({ response, json: body });
  });
  const loadedBrackenHistory = page.waitForResponse(response => brackenHistory.test(response.url()) && response.ok());
  await page.reload();
  await loadedBrackenHistory;
  await page.getByText(/Fern checked the notebook and Pip pulled the findings together/).waitFor();
  assert.equal(await page.getByText(/Fern checked the notebook and Pip pulled the findings together/).count(),1);
  const ownExample = page.locator(".msg.me .bubble").filter({ hasText: /Ask Fern to check the workshop notebook/ });
  assert.equal(await ownExample.count(), 1);
  assert.doesNotMatch(await ownExample.innerText(), /memory:recall|Earlier reminder for the model/);
  await page.unroute(brackenHistory);

  const briefing = page.getByRole("article", { name: "Workshop catch-up", exact: true });
  const pending = briefing.getByRole("link", { name: "Review request: Competitor pricing scan", exact: true });
  const pipReport = briefing.getByRole("link", { name: "Read report: What people keep asking us", exact: true });
  await message.fill("Keep this draft");
  await button("Catch me up").click();
  await pending.waitFor();
  assert.equal(await pipReport.count(), 1);
  assert.equal(await pipReport.getAttribute("href"), "/artifacts/support-report?version=1");
  assert.equal(await message.inputValue(), "Keep this draft");
  await pending.click();
  await button("Approve once").click();
  await link("Read delivery →").waitFor();
  await link("Hob home").click();
  await button("Catch me up").click();
  await briefing.getByText("Nothing waiting for a decision.", { exact: true }).waitFor();
  assert.equal(await pending.count(), 0);
  assert.equal(await message.inputValue(), "Keep this draft");
  await page.route("**/v1/task-approvals?**", route => route.fulfill({ status: 503, body: "unavailable" }));
  await briefing.getByRole("button", { name: "Refresh catch-up" }).click();
  await briefing.getByText("Task approvals: unavailable.", { exact: true }).waitFor();
  assert.equal(await briefing.getByText("Nothing waiting for a decision.", { exact: true }).count(), 0);
  await page.unroute("**/v1/task-approvals?**");
  await briefing.getByRole("button", { name: "Refresh catch-up" }).click();
  await briefing.getByText("Nothing waiting for a decision.", { exact: true }).waitFor();
  assert.equal(await briefing.count(), 1);
  await pipReport.click();
  await page.getByRole("heading", { name: "What people keep asking us", exact: true }).waitFor();
  assert.match(page.url(), /\/artifacts\/support-report\?version=1$/);
  await page.goto(origin+"/jobs/pricing-scan");
  await link("Read delivery →").click();
  const delivery = page.getByRole("region", { name: "Delivery" });
  await delivery.getByRole("heading", { name: "Findings" }).waitFor();
  await delivery.getByRole("link", { name: "Report details" }).click();
  await page.getByRole("heading", { name: "Findings" }).waitFor();
  await link("Ask Fern").click();
  await page.getByText("Asking about", { exact: true }).waitFor();
  assert.match(page.url(), /\/bots\/fern\?report=pricing-scan&version=1$/);
  assert.equal(await message.inputValue(), "");
  await message.fill("What were the findings?");
  const reportRequest = page.waitForRequest(r => r.method() === "POST" && r.url().endsWith("/v1/chat-turns"));
  await button("Send").click();
  assert.deepEqual((await reportRequest).postDataJSON().report, { id: "pricing-scan", version: 1 });
  await page.getByText("From Competitor pricing scan (v1):", {exact:true}).waitFor();
  await button("Remove report context").click();
  assert.equal(new URL(page.url()).searchParams.has("report"),false);
  await page.goto(origin+"/inbox/support-report");
  const download = page.waitForEvent("download");
  await page.getByRole("link", { name: /support-report\.pdf/ }).click();
  assert.match((await readFile(await (await download).path())).subarray(0, 10).toString(), /^%PDF-1\.4/);
  await button("Archive").click();
  await link("Files").click();
  await page.getByLabel("Search artifacts").fill("What people keep");
  await page.getByRole("link", { name: /What people keep asking us/ }).click();
  const path = new URL(page.url()).pathname;
  await page.getByLabel("What would you like changed or reviewed?").fill("Add a named next step");
  await button("Request revision").click();
  await page.getByRole("option", { name: "v2" }).waitFor({state:"attached"});
  await button("Compare versions").click();
  await page.getByRole("heading", { name: "Version 1" }).waitFor();
  await button("Approve v2").click();
  await page.getByLabel("Hob account (try reviewer)").fill("reviewer");
  await button("Grant access").click();
  await page.getByLabel("Restricted link").waitFor();
  const restricted = await page.getByLabel("Restricted link").inputValue();
  await link("Account settings").click();
  await button("Use sample reviewer").click();
  await page.goto(restricted);
  await page.getByRole("heading", { name: "What people keep asking us" }).waitFor();
  assert.match(await page.locator("main").innerText(), /Shared report · v2/i);
  await link("Account settings").click();
  await button("Use sample owner").click();
  await page.getByRole("heading", { name: "Settings", exact: true }).waitFor();
  await page.goto(origin+path);
  const revocation = page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === `/v1/hearth${path}` && r.request().postDataJSON()?.action === "revoke");
  await button("Revoke").click();
  assert.ok((await revocation).ok(), "revoking the share failed");
  await button("Revoke").waitFor({ state: "hidden" });
  await link("Account settings").click();
  await button("Use sample reviewer").click();
  const denied = page.waitForResponse(r => r.request().method() === "GET" && new URL(r.url()).pathname.startsWith("/v1/hearth/shared/"));
  await page.goto(restricted);
  assert.equal((await denied).status(), 404, "the revoked reviewer can still open the saved URL");
  await page.getByRole("main").getByText("This version is unavailable to your account.", { exact: true }).waitFor();
  assert.equal(await page.getByRole("heading", { name: "What people keep asking us" }).count(), 0);
  await link("Account settings").click();
  await button("Use sample owner").click();
  await page.getByRole("heading", { name: "Settings", exact: true }).waitFor();
  await page.goto(origin+"/schedules");
  await link("Add a monitor").click();
  await button("Fill sample connection").click();
  await button("Test read-only check").click();
  await page.getByText("Read-only check succeeded: healthy").waitFor();
  await page.getByLabel("Apply a specific fix on a match").check();
  await page.getByLabel("On a match, run this exact action once and check the result.").check();
  await button("Save standing brief").click();
  await page.getByRole("heading", { name: "Provisioning watch" }).waitFor();
  await page.getByText(/^Checked: healthy · Last/).waitFor();
  await button("Simulate a failure").click();
  await page.getByText("Sample source now reports failure.").waitFor();
  await button("Check now").click();
  await page.getByText(/^Fix verified\. Observed: healthy · Last/).waitFor();
  await link("New schedule").click();
  await page.getByText("Sample jobs",{exact:true}).click();
  await button("Use sample brief").click();
  await page.getByLabel("Repeat").selectOption("quick");
  await button("Create recurring schedule").click();
  await button("Run now").click();
  await link("Last job").click();
  await link("Read delivery →").waitFor();

  await page.setViewportSize({width:390,height:844});
  await page.goto(origin);
  await page.getByRole("textbox",{name:"Message"}).waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  await page.goto(origin+"/inbox");
  await page.getByRole("heading", { name: "Inbox", exact: true }).waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  await page.locator(".hb-mail:not(.needs)").first().click();
  await page.waitForURL(/inbox\//);
  await page.locator(".hb-inbox-list").waitFor({ state: "hidden" });
  await workspace.getByRole("link", { name: "Chat", exact: true }).waitFor({ state: "visible" });
  await link("Back to Inbox").click();
  await page.locator(".hb-inbox-list").waitFor();
  await workspace.getByRole("link", { name: "Chat", exact: true }).click();
  await page.getByRole("heading", { name:"Bracken", exact:true }).waitFor();
  const composer = await message.boundingBox();
  await button("Catch me up").click();
  await briefing.getByRole("heading", { name: "Workshop catch-up", exact: true }).waitFor();
  await briefing.getByText(/Checked at/).waitFor();
  assert.ok(await page.evaluate(() => {
    const card = document.querySelector(".hb-catch-up").getBoundingClientRect();
    return card.left >= 0 && card.right <= innerWidth;
  }), "the briefing overflowed the phone viewport");
  assert.deepEqual(await message.boundingBox(), composer, "opening the briefing moved the composer");
  await briefing.getByRole("button", { name: "Close catch-up" }).click();
  assert.equal(await briefing.count(), 0);
  assert.equal(await button("Catch me up").evaluate(el => el === document.activeElement), true);

  // Switch the roster returned by the preview into two workshops to exercise
  // resetting an open briefing when the active workshop changes.
  await page.route("**/v1/groups", async route => {
    const response = await route.fetch();
    const original = await response.json();
    await route.fulfill({ response, json: { groups: [...original.groups, { id: "other", name: "Other workshop", bots: 1 }] } });
  });
  await page.route("**/v1/bots", async route => {
    const response = await route.fetch();
    const original = await response.json();
    await route.fulfill({ response, json: { bots: original.bots.map(b => b.id === "pip" ? { ...b, group_id: "other" } : b) } });
  });
  await page.reload();
  await button("Catch me up").click();
  await briefing.getByText(/Checked at/).waitFor();
  await page.getByLabel("Workshop", { exact: true }).selectOption("other");
  await page.getByRole("heading", { name: "Pip", exact: true }).waitFor();
  assert.equal(await briefing.count(), 0);
  await button("Catch me up").click();
  await briefing.getByText(/Checked at/).waitFor();
  assert.equal(await pipReport.count(), 0, "a report from Hollow Lane was shown in another workshop");

  // Exercise the NewBot component against controlled tool discovery and
  // creation results. Its suggested first task must remain an unsent draft.
  const catalog = await browser.newPage({ serviceWorkers: "block" });
  catalog.on("pageerror", e => errors.push(e.message));
  let created;
  let toolUnavailable = true;
  let sentTurns = 0;
  await catalog.route("**/v1/tools", route => toolUnavailable
    ? route.fulfill({ status: 503, json: { error: "tools offline" } })
    : route.fulfill({ json: { tools: [{ name: "web_search" }] } }));
  await catalog.route("**/v1/bots", async route => {
    if (route.request().method() === "POST") {
      created = { ...route.request().postDataJSON(), enabled: true, revision: "1" };
      return route.fulfill({ json: created });
    }
    const response = await route.fetch();
    const payload = await response.json();
    await route.fulfill({ response, json: { bots: created ? [...payload.bots, created] : payload.bots } });
  });
  await catalog.route("**/v1/bots/researcher", route => route.fulfill({ json: created }));
  await catalog.route("**/v1/chat-turns**", route => {
    if (route.request().method() === "POST") sentTurns++;
    return route.continue();
  });
  await catalog.goto(origin + "/bots/new");
  await catalog.getByRole("button", { name: "Choose Researcher" }).click();
  await catalog.getByRole("heading", { name: "Make Researcher yours" }).waitFor();
  assert.equal(await catalog.getByLabel("Display name").inputValue(), "Researcher");
  await catalog.getByText("Could not load this node’s tools.").waitFor();
  assert.ok(await catalog.getByRole("button", { name: "Create agent" }).isDisabled());
  await catalog.getByRole("button", { name: /Back to catalog/ }).click();
  await catalog.getByRole("button", { name: "Make your own", exact: true }).click();
  assert.equal(await catalog.getByLabel("Display name").inputValue(), "");
  assert.equal(await catalog.getByLabel("Instructions", { exact: true }).inputValue(), "");
  await catalog.getByRole("button", { name: /Back to catalog/ }).click();
  await catalog.getByRole("button", { name: "Choose Researcher" }).click();
  toolUnavailable = false;
  await catalog.getByRole("button", { name: "Retry tools" }).click();
  await catalog.getByText("Available here: web_search.", { exact: true }).waitFor();
  await catalog.getByRole("button", { name: "Create agent" }).click();
  await catalog.waitForURL(origin + "/bots/researcher");
  await catalog.getByRole("heading", { name: "Researcher", exact: true }).waitFor();
  const firstTask = await catalog.getByRole("textbox", { name: "Message", exact: true }).inputValue({ timeout: 8000 });
  assert.match(firstTask, /^Research a topic I give you\./);
  assert.deepEqual(created.tools, ["web_search"]);
  assert.equal(sentTurns, 0);
  await catalog.close();
  assert.deepEqual(errors, []);
  console.log("Hob workspace: live clock replies, no unrelated handoffs, main and specialist chat, optional attachment, reload, catch-up, approvals, files, sharing and recurring work passed.");
} finally {
  await browser?.close();
  if (server.exitCode === null) { const done = once(server, "exit"); server.kill(); await done; }
  await rm(data, { recursive: true, force: true });
}
