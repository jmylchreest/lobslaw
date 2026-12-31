// The Inbox: its filters, reading pane, versions and archive, on desktop and phone.
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { expect } from "playwright/test";
import { assertHobAccessibility, pipsWork, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post, snapshot }) => {
  const page = await browser.newPage({ viewport: { width: 390, height: 844 }, serviceWorkers: "block", timezoneId: "UTC" });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const link = (name) => page.getByRole("link", { name, exact: true });
  const workspace = page.getByRole("navigation", { name: "Sections", exact: true });
  // Two runs of the example leave two versions of one brief.
  const { chatExample } = await snapshot();
  const briefed = (async () => {
    for (const id of ["chat-brief-1", "chat-brief-2"]) {
      await post("/v1/chat-turns", { id, bot: "bracken", message: chatExample });
      await expect.poll(async () => (await fetch(`${origin}/v1/chat-turns/${id}`)).json().then(turn => turn.state), { timeout: 30_000 }).toBe("completed");
    }
  })();
  await page.goto(origin+"/inbox");
  await page.getByRole("heading", { name: "Inbox", exact: true }).waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  await page.getByRole("region", { name: "Inbox", exact: true }).getByRole("button", { name: /What people keep asking us/ }).first().click();
  await page.waitForURL(/inbox\//);
  await page.locator(".hb-inbox-list").waitFor({ state: "hidden" });
  await workspace.getByRole("link", { name: "Chat", exact: true }).waitFor({ state: "visible" });
  await link("Back to Inbox").click();
  await page.locator(".hb-inbox-list").waitFor();
  await workspace.getByRole("link", { name: "Chat", exact: true }).click();
  await page.getByRole("heading", { name:"Bracken", exact:true }).waitFor();

  await briefed;
  await page.goto(origin + "/inbox");
  const groupedBrief = page.getByRole("region", { name: "Inbox", exact: true }).getByRole("button").filter({ has: page.getByText(/^Workshop brief( · \d+ versions)?$/) });
  await groupedBrief.getByText("Workshop brief · 2 versions", { exact: true }).waitFor();
  assert.equal(await groupedBrief.count(), 1);
  assert.equal(await groupedBrief.getByRole("img", { name: "Unread", exact: true }).count(), 1);
  await groupedBrief.click();
  // Opening the latest version reads the earlier one it replaces.
  await groupedBrief.getByRole("img", { name: "Unread", exact: true }).waitFor({ state: "detached" });
  const versions = page.locator(".hb-delivery-versions");
  await versions.getByText("All 2 versions", { exact: true }).click();
  assert.equal(await versions.getByRole("link").count(), 2);
  await versions.getByRole("link").last().click();
  await page.getByRole("region", { name: "Delivery", exact: true }).getByRole("heading", { name: "Workshop brief", exact: true }).waitFor();
  // Slow, so it starts before the checks that need it.
  const pipsPart = pipsWork({ post, snapshot });
  // Archiving any version archives the group, so an older one doesn't reappear in its place.
  // A failed update leaves the whole group as it was, with Archive still offered.
  await page.route("**/v1/hearth/deliveries/**", route => route.fulfill({ status: 503, json: { error: "Inbox is busy" } }));
  await button("Archive").click();
  await page.getByText("Inbox is busy").first().waitFor();
  await page.unroute("**/v1/hearth/deliveries/**");
  assert.equal(await button("Archive").isEnabled(), true, "a failed archive took away the Archive retry");
  // One request archives the group; the controls wait for it.
  const groupWrites = [];
  let release;
  const held = new Promise(resolve => { release = resolve; });
  await page.route("**/v1/hearth/deliveries/**", async route => { groupWrites.push(route.request().postDataJSON()); await held; await route.continue(); });
  await button("Archive").click();
  assert.equal(await button("Archive").isDisabled(), true, "Archive stayed enabled while the group was updating");
  release();
  await page.getByRole("status").filter({ hasText: "Delivery archived." }).waitFor();
  await page.unroute("**/v1/hearth/deliveries/**");
  assert.equal(groupWrites.length, 1);
  assert.equal(groupWrites[0].versions.length, 1);
  await page.goto(origin + "/inbox");
  await page.getByRole("region", { name: "Inbox", exact: true }).getByRole("button", { name: /What people keep asking us/ }).first().waitFor();
  assert.equal(await groupedBrief.count(), 0);
  await page.goto(origin + "/inbox?filter=archived");
  await groupedBrief.getByText("Workshop brief · 2 versions", { exact: true }).waitFor();
  await groupedBrief.click();
  await button("Restore to Inbox").click();
  await page.getByRole("status").filter({ hasText: "Restored to your Inbox." }).waitFor();
  await page.goto(origin + "/inbox");
  await groupedBrief.getByText("Workshop brief · 2 versions", { exact: true }).waitFor();
  assert.equal(await groupedBrief.count(), 1);

  await page.setViewportSize({ width: 1440, height: 950 });
  await page.goto(origin+"/inbox/support-report");
  const download = page.waitForEvent("download");
  await page.getByRole("link", { name: /support-report\.pdf/ }).click();
  assert.match((await readFile(await (await download).path())).subarray(0, 10).toString(), /^%PDF-1\.4/);
  await button("Archive").click();
  await page.waitForURL(url => url.pathname === "/inbox");

  // The Inbox with a report from Pip, its revision and a request.
  {
    const teamContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const teamPage = await teamContext.newPage();
    const { report, deliveries } = await pipsPart;
    const latest = deliveries[1].id;
    await teamPage.goto(origin + "/inbox");
    await teamPage.getByRole("heading", { name: "Inbox", exact: true, level: 1 }).waitFor();
    const inboxList = teamPage.getByRole("region", { name: "Inbox", exact: true });
    const segment = name => inboxList.getByRole("group", { name: "Filter", exact: true }).getByRole("button", { name, exact: true });
    const unreadDot = teamPage.getByRole("img", { name: "Unread", exact: true });
    const reportRow = inboxList.getByRole("button", { name: /Inbox reading check · 2 versions/ });
    const pipAsks = inboxList.getByRole("article", { name: "Pip wants to open Sample notebook", exact: true });
    await reportRow.waitFor();
    await pipAsks.waitFor();
    await expect(segment("All")).toHaveAttribute("aria-pressed", "true");
    // Needs you shows the requests and nothing else; the label carries the count.
    await segment(/^Needs you · \d+$/).click();
    await teamPage.waitForURL(origin + "/inbox?filter=needs");
    await expect(segment(/^Needs you/)).toHaveAttribute("aria-pressed", "true");
    await expect(segment("All")).toHaveAttribute("aria-pressed", "false");
    await expect(pipAsks.getByRole("button", { name: "Approve once", exact: true })).toBeVisible();
    await expect(pipAsks.getByRole("button", { name: "Ask why", exact: true })).toHaveAccessibleDescription("Pip wants to open Sample notebook");
    await expect(pipAsks.getByRole("link", { name: "Details", exact: true })).toHaveCount(0);
    await expect(reportRow).toHaveCount(0);
    // Unread lists the new report and only rows that carry the unread dot, and no requests.
    await segment(/^Unread · \d+$/).click();
    await teamPage.waitForURL(origin + "/inbox?filter=unread");
    await expect(segment(/^Unread/)).toHaveAttribute("aria-pressed", "true");
    await expect(reportRow.getByRole("img", { name: "Unread", exact: true })).toBeVisible();
    await expect(inboxList.getByRole("button").filter({ has: teamPage.locator("time") }).filter({ hasNot: unreadDot })).toHaveCount(0);
    await expect(pipAsks).toHaveCount(0);
    await segment("All").click();
    await teamPage.waitForURL(origin + "/inbox");
    await expect(segment("All")).toHaveAttribute("aria-pressed", "true");
    await assertHobAccessibility(teamPage);

    // The reading pane reads the revision as a document: numbered findings, its files and the version's actions.
    await reportRow.click();
    await teamPage.waitForURL(origin + "/inbox/" + encodeURIComponent(latest));
    const reader = teamPage.getByRole("region", { name: "Delivery", exact: true });
    await reader.getByRole("heading", { name: "Inbox reading check", level: 2, exact: true }).waitFor();
    await reader.getByText("Pip delivered a report", { exact: false }).waitFor();
    await reader.getByText("v2", { exact: true }).waitFor();
    const findings = reader.getByRole("listitem").filter({ has: teamPage.getByRole("heading", { level: 3 }) });
    await findings.first().waitFor();
    assert.deepEqual(await findings.getByRole("heading", { level: 3 }).allTextContents(), ["Requested changes", "Revised findings"]);
    assert.equal(await findings.first().evaluate(el => el.parentElement.tagName), "OL", "the findings are not a numbered list");
    const files = reader.getByRole("list", { name: "Attached files", exact: true });
    await expect(files.getByRole("link")).toHaveCount(2);
    for (const format of ["pdf", "csv"]) {
      const file = files.getByRole("link", { name: new RegExp(`report\\.${format}`) });
      await expect(file).toHaveAttribute("href", `/v1/hearth/artifacts/${encodeURIComponent(report.id)}/2/${format}`);
      await expect(file).toHaveAttribute("download", `report.${format}`);
    }
    await expect(reader.getByRole("link", { name: "Ask Pip", exact: true })).toHaveAttribute("href", `/bots/pip?report=${encodeURIComponent(report.id)}&version=2`);
    await expect(reader.getByRole("link", { name: "Share", exact: true })).toHaveAttribute("href", `/artifacts/${encodeURIComponent(report.id)}?version=2&section=share`);
    await assertHobAccessibility(teamPage);
    // Approve version approves the version shown, then steps aside.
    await reader.getByRole("button", { name: "Approve version", exact: true }).click();
    await teamPage.getByRole("status").filter({ hasText: "Version 2 approved." }).waitFor();
    // The button that had focus is gone, so focus moves to the badge that now says Approved rather than to the page.
    const approvedBadge = reader.getByText("v2 · Approved", { exact: true });
    await approvedBadge.waitFor();
    await expect(approvedBadge).toBeFocused();
    assert.notEqual(await teamPage.evaluate(() => document.activeElement?.tagName), "BODY", "focus fell to the page after Approve version");
    await expect(reader.getByRole("button", { name: "Approve version", exact: true })).toHaveCount(0);
    assert.equal((await snapshot()).artifacts.find(a => a.id === report.id).approved, 2);
    await assertHobAccessibility(teamPage);
    await teamContext.close();
  }
});
