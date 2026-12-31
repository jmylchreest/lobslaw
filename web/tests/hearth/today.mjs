// The Today panel and sheet: what needs you, what arrived, the calendar and other workshops.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, openSettings, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post }) => {
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const link = (name) => page.getByRole("link", { name, exact: true });
  const message = page.getByRole("textbox", {name:"Message"});
  await page.route("**/v1/hearth/daily-agenda?**", route => route.fulfill({ json: { complete: true, timezone: "UTC", events: [
    { title: "Workshop planning", start: new Date().toISOString(), allDay: false, calendar: "Work", link: "https://calendar.google.com/calendar/event?eid=example" },
  ] } }));
  await page.goto(origin);
  await page.getByRole("heading", { name: "Bracken", exact: true }).waitFor();
  const today = page.getByRole("complementary", { name: "Today", exact: true });
  const calendar = today.getByRole("region", { name: "Calendar", exact: true });
  assert.equal(await calendar.getByRole("link", { name: "Workshop planning" }).getAttribute("href"), "https://calendar.google.com/calendar/event?eid=example");
  // The sample's request reads the same on every surface and is answered here in one click.
  await today.getByText("Fern wants to open Sample notebook", { exact: true }).waitFor();
  assert.equal(await today.getByRole("button", { name: "Approve once", exact: true }).count(), 1);
  await today.getByRole("status").getByText(/checked at/).waitFor();
  await expect(today.locator('[aria-busy="true"]')).toHaveCount(0);
  await assertHobAccessibility(page);
  // Catch me up checks the workshop again: hold one source so the check is seen running, then finishing.
  let releaseCheck;
  const heldCheck = new Promise(resolve => { releaseCheck = resolve; });
  const approvalsSource = url => url.pathname === "/v1/task-approvals";
  await page.route(approvalsSource, async route => { await heldCheck; await route.continue(); });
  await button("Catch me up").click();
  await today.getByRole("status").getByText("Checking the workshop…", { exact: true }).waitFor();
  releaseCheck();
  await page.unroute(approvalsSource);
  await today.getByRole("status").getByText(/checked at/).waitFor();
  assert.ok(await button("Catch me up").evaluate(el => document.activeElement === el));
  await page.goto(origin + "/settings/delivery");
  // Settings hides the Today panel for this browser; the header's Today button still opens it as a sheet.
  const showToday = page.getByRole("checkbox", { name: "Show the Today panel" });
  assert.equal(await showToday.isChecked(), true);
  await showToday.uncheck();
  await link("Hob home").click();
  await button("Today").waitFor();
  assert.equal(await today.count(), 0, "the hidden Today panel still showed");
  await page.reload();
  await button("Today").waitFor();
  assert.equal(await today.count(), 0, "the hidden Today panel returned after reload");
  await openSettings(page);
  await showToday.check();
  await link("Hob home").click();
  await today.waitFor();

  const pending = today.getByRole("button", { name: "Approve once", exact: true });
  const pipReport = today.getByRole("region", { name: "Delivered · 24h", exact: true }).getByRole("link", { name: /^What people keep asking us/ });
  await message.fill("Keep this draft");
  await button("Catch me up").click();
  await pending.waitFor();
  assert.equal(await pipReport.count(), 1);
  assert.match(await pipReport.getAttribute("href"), /^\/inbox\/[^/]+$/);
  assert.equal(await message.inputValue(), "Keep this draft");
  await pending.click();
  await today.getByText("Nothing needs you.", { exact: true }).waitFor();
  await page.getByRole("status").filter({ hasText: "Approved once." }).waitFor();
  await page.waitForFunction(() => document.activeElement && document.activeElement !== document.body);
  assert.ok(await page.evaluate(() => {
    const focused = document.activeElement;
    const todayHeading = document.querySelector("aside.hb-today h2");
    return focused === todayHeading || !!focused?.closest(".hb-request-actions");
  }), "focus fell to the page after Approve once");
  await button("Catch me up").click();
  await today.getByText("Nothing needs you.", { exact: true }).waitFor();
  assert.equal(await pending.count(), 0);
  assert.equal(await message.inputValue(), "Keep this draft");
  await page.route("**/v1/task-approvals?**", route => route.fulfill({ status: 503, body: "unavailable" }));
  await button("Catch me up").click();
  await today.getByText("Task approvals: unavailable.", { exact: true }).waitFor();
  assert.equal(await today.getByText("Nothing needs you.", { exact: true }).count(), 0);
  await page.unroute("**/v1/task-approvals?**");
  await button("Catch me up").click();
  await today.getByText("Nothing needs you.", { exact: true }).waitFor();
  assert.equal(await today.count(), 1);
  await pipReport.click();
  await page.getByRole("region", { name: "Delivery", exact: true }).getByRole("heading", { name: "What people keep asking us", exact: true }).waitFor();
  assert.match(page.url(), /\/inbox\/[^/]+$/);

  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(origin);
  await page.getByRole("heading", { name: "Bracken", exact: true }).waitFor();
  // Below 1280px the header's Today button opens the panel as a modal sheet; on a phone it fills the screen.
  assert.ok(await page.evaluate(() => {
    const thread = document.querySelector(".hb-room .thread").getBoundingClientRect();
    const composer = document.querySelector(".composer-reveal").getBoundingClientRect();
    return Math.min(thread.bottom, composer.top) - Math.max(thread.top, 0) >= 120;
  }), "the header and composer hid the thread");
  const composer = await message.boundingBox();
  await button("Today").click();
  const sheet = page.getByRole("dialog", { name: "Today", exact: true });
  await sheet.getByRole("status").getByText(/checked at/).waitFor();
  assert.ok(await sheet.getByRole("heading", { name: "Today", exact: true }).evaluate(el => el === document.activeElement), "the Today sheet did not take focus");
  // It slides in from the right, so measure once it has landed.
  assert.ok(await sheet.evaluate(async el => {
    await Promise.all(el.getAnimations().map(animation => animation.finished));
    const box = el.getBoundingClientRect();
    return box.left >= 0 && box.right <= innerWidth;
  }), "the Today sheet overflowed the phone viewport");
  await sheet.getByRole("button", { name: "Catch me up" }).click();
  await sheet.getByRole("status").getByText(/checked at/).waitFor();
  await page.keyboard.press("Escape");
  await sheet.waitFor({ state: "detached" });
  assert.deepEqual(await message.boundingBox(), composer, "the Today sheet moved the composer");
  assert.equal(await button("Today").evaluate(el => el === document.activeElement), true);
  const todayButtonFocused = () => button("Today").evaluate(el => el === document.activeElement);
  await button("Today").click();
  await sheet.getByRole("button", { name: "Close Today", exact: true }).click();
  await sheet.waitFor({ state: "detached" });
  assert.ok(await todayButtonFocused(), "closing the Today sheet lost focus");
  // Between phone and 1280px the sheet leaves the chat dimmed beside it; a click there closes it.
  await page.setViewportSize({ width: 1024, height: 844 });
  await page.locator(".hb-top").waitFor({ state: "detached" });
  await button("Today").click();
  await sheet.evaluate(el => Promise.all(el.getAnimations().map(animation => animation.finished)));
  const sheetBox = await sheet.boundingBox();
  assert.ok(sheetBox.x >= 24, "the Today sheet left no backdrop to click");
  await page.mouse.click(sheetBox.x / 2, 422);
  await sheet.waitFor({ state: "detached" });
  assert.ok(await todayButtonFocused(), "clicking beside the Today sheet lost focus");
  // Widening to the column closes the sheet rather than leaving a modal over the column.
  await button("Today").click();
  await sheet.waitFor();
  await page.setViewportSize({ width: 1440, height: 844 });
  await sheet.waitFor({ state: "detached" });
  await today.getByRole("heading", { name: "Today", exact: true }).waitFor();
  assert.equal(await page.locator("dialog[open]").count(), 0, "a modal stayed open over the Today column");
  await message.focus();
  assert.ok(await message.evaluate(el => el === document.activeElement), "the chat stayed inert after the sheet closed");
  await page.setViewportSize({ width: 390, height: 844 });
  await page.locator(".hb-top").waitFor();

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
  // The workshop switcher sits beside the wordmark on desktop and in the header on phones.
  await page.setViewportSize({ width: 1440, height: 950 });
  await page.locator(".hb-brand").getByLabel("Workshop", { exact: true }).waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  await page.locator(".hb-top").getByLabel("Workshop", { exact: true }).waitFor();
  await button("Today").click();
  await sheet.getByRole("status").getByText(/checked at/).waitFor();
  await page.keyboard.press("Escape");
  await sheet.waitFor({ state: "detached" });
  await page.getByLabel("Workshop", { exact: true }).selectOption("other");
  await page.getByRole("heading", { name: "Pip", exact: true }).waitFor();
  await button("Today").click();
  await sheet.getByRole("status").getByText(/checked at/).waitFor();
  assert.equal(await sheet.getByText(/What people keep asking us/).count(), 0, "a report from Hollow Lane was shown in another workshop");
  await page.keyboard.press("Escape");
  await sheet.waitFor({ state: "detached" });

  const midnight = await browser.newPage({ serviceWorkers: "block", timezoneId: "UTC" });
  await midnight.clock.install({ time: new Date("2026-12-03T23:59:45Z") });
  const start = "2026-12-03";
  await midnight.route("**/v1/hearth/daily-agenda?**", async route => {
    const day = await midnight.evaluate(() => new Date().toISOString().slice(0, 10));
    await route.fulfill({ json: { complete: true, timezone: "UTC", events: [
      { title: day === start ? "Before midnight" : "After midnight", start: `${day}T10:00:00Z`, allDay: false, calendar: "Work" },
    ] } });
  });
  await midnight.goto(origin);
  await midnight.getByRole("complementary", { name: "Today", exact: true }).waitFor();
  await midnight.getByText("Before midnight", { exact: false }).waitFor();
  await midnight.clock.fastForward(31_000);
  await midnight.getByText("After midnight", { exact: false }).waitFor();
  assert.equal(await midnight.getByText("Before midnight", { exact: false }).count(), 0);
  await midnight.close();
  // The workshop has no calendar service, so its agenda says not_configured and the panel invites a connection.
  const unconnected = await browser.newPage({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block" });
  await unconnected.goto(origin);
  const connect = unconnected.getByRole("complementary", { name: "Today", exact: true }).getByRole("region", { name: "Calendar", exact: true }).getByRole("link", { name: "How to connect (opens in a new tab)", exact: true });
  assert.match(await connect.getAttribute("href"), /docs\/user\/features\/google-calendar\.md$/);
  assert.equal(await unconnected.getByText("Calendar couldn’t be refreshed.", { exact: true }).count(), 0);
  await unconnected.close();

  // The panel's cards, in their own browser.
  {
    const warmContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const warmPage = await warmContext.newPage();
    // Bracken has handed out two steps and one is done; a real task waits on Fern's approval.
    const handedAt = new Date(Date.now() - 60_000).toISOString(), doneAt = new Date(Date.now() - 30_000).toISOString();
    await warmPage.route(url => url.pathname === "/v1/activity", route => route.fulfill({ json: { items: [
      { id: "underway-check", recipient: "fern", sender: "bot:bracken", kind: "task", status: "done", priority: 0, attempts: 1, subject: "Check the price list", origin_turn_id: "underway-turn", created_at: handedAt, completed_at: doneAt },
      { id: "underway-write", recipient: "pip", sender: "bot:bracken", kind: "task", status: "claimed", priority: 0, attempts: 1, subject: "Write up the price changes", origin_turn_id: "underway-turn", created_at: doneAt },
    ] } }));
    await warmPage.route(url => url.pathname === "/v1/task-approvals", route => route.fulfill({ json: { records: [
      { id: "real-task", actor: "bot:fern", state: "TASK_APPROVAL_STATE_WAITING", revision: "3", createdAt: new Date().toISOString(), operation: { action: "send", resource: "email", summary: "Send the price summary" } },
    ] } }));
    await warmPage.goto(origin);
    await warmPage.getByRole("heading", { name: "Bracken", exact: true }).waitFor();
    await post("/v1/hearth/jobs", { request: "today-sample", title: "Today notebook check", outcome: "Check the notebook [sample approval]", bot: "fern", team: "hollow", context: "", formats: [] });

    // The Today column lists its cards in a fixed order from 1280px, and gives way to the header's Today button below that.
    const today = warmPage.getByRole("complementary", { name: "Today", exact: true });
    const cards = ["Needs you", "Underway", "Delivered · 24h", "Calendar", "Coming up"];
    for (const width of [1440, 1280]) {
      await warmPage.setViewportSize({ width, height: 950 });
      await today.waitFor();
      assert.deepEqual(await today.getByRole("heading", { level: 3 }).allTextContents(), cards, `the Today cards are out of order at ${width}px`);
    }
    await warmPage.setViewportSize({ width: 1279, height: 950 });
    await today.waitFor({ state: "detached" });
    await warmPage.getByRole("button", { name: "Today", exact: true }).waitFor();
    await warmPage.setViewportSize({ width: 1440, height: 950 });
    // Needs you answers the sample in one click and sends a real task to the review drawer.
    const needs = today.getByRole("region", { name: "Needs you", exact: true });
    const sampleRequest = needs.getByRole("listitem").filter({ has: warmPage.getByRole("button", { name: "Approve once", exact: true }) });
    await expect(sampleRequest).toHaveCount(1, { timeout: 15_000 });
    await expect(sampleRequest.getByRole("button", { name: "Deny", exact: true })).toBeVisible();
    await sampleRequest.getByRole("button", { name: "Approve once", exact: true }).click();
    await expect(sampleRequest).toHaveCount(0);
    const review = needs.getByRole("button", { name: "Review", exact: true });
    await expect(review).toHaveCount(1);
    await expect(review).toHaveAttribute("aria-haspopup", "dialog");
    // Underway shows the handed-out work with its step fraction, without a progress bar.
    const underway = today.getByRole("region", { name: "Underway", exact: true });
    const running = underway.getByRole("link", { name: "Write up the price changes, step 2 of 2", exact: true });
    await expect(running).toBeVisible({ timeout: 15_000 });
    await expect(running.getByText("Step 2 of 2", { exact: true })).toBeVisible();
    await expect(underway.getByRole("progressbar")).toHaveCount(0);
    await warmContext.close();
  }
});
