// The phone's header, bottom bar and touch sizes.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertTapArea, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post, snapshot }) => {
  const page = await browser.newPage({ viewport: { width: 390, height: 844 }, serviceWorkers: "block", timezoneId: "UTC" });
  await page.goto(origin + "/bots/bracken");
  await page.getByRole("textbox",{name:"Message"}).waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  const assertPhoneWorkspaceHeader = async () => {
    assert.ok(await page.locator(".hb-top").evaluate(header => {
      const workshop = header.querySelector(".hb-workshop"), style = getComputedStyle(workshop);
      const box = workshop.getBoundingClientRect(), headerBox = header.getBoundingClientRect();
      const actions = header.querySelector(".hb-top-actions").getBoundingClientRect();
      return style.whiteSpace === "nowrap" && workshop.clientHeight <= parseFloat(style.lineHeight) + 1
        && box.left >= headerBox.left && box.right <= actions.left && actions.right <= headerBox.right;
    }), "phone workspace header wrapped or overflowed");
  };
  await assertPhoneWorkspaceHeader();
  // The header is the same on every page that has one, apart from the open room's own buttons.
  const phoneHeader = () => page.locator(".hb-top").evaluate(header => [...header.querySelectorAll(".hb-workshop, .hb-chips a")].map(el => el.textContent.trim()));
  const phoneChatHeader = await phoneHeader();
  for (const [path, heading] of [["/artifacts", "Files"], ["/schedules", "Schedules"]]) {
    await page.goto(origin + path);
    await page.getByRole("heading", { name: heading, level: 1, exact: true }).waitFor();
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `${heading} scrolls sideways on a phone`);
    await assertPhoneWorkspaceHeader();
    assert.deepEqual(await phoneHeader(), phoneChatHeader);
  }

  // What needs you leads the row, then goes back to its place once answered.
  const chips = page.locator(".hb-chips a"), row = page.locator(".hb-chips");
  const chipOrder = () => chips.evaluateAll(all => all.map(el => (el.getAttribute("aria-label") ?? el.querySelector(".sr-only").textContent).split(",")[0]));
  assert.deepEqual(await chipOrder(), ["Fern", "HOB-2", "Bracken", "Pip"]);
  assert.ok(await row.evaluate(el => el.scrollWidth <= el.clientWidth), "three hobs and a job do not fit a phone");
  await page.setViewportSize({ width: 320, height: 640 });
  await row.evaluate(el => el.scrollTo(el.scrollWidth, 0));
  assert.ok(await row.evaluate(el => el.lastElementChild.getBoundingClientRect().right <= el.getBoundingClientRect().right - 20), "the last chip stays under the fade");
  await page.setViewportSize({ width: 390, height: 844 });
  const lead = page.getByRole("navigation", { name: "Hobs and jobs", exact: true }).getByRole("link", { name: /^Bracken, / });
  await lead.focus();
  // Answered here, so only the requests asked for below are waiting.
  await post("/v1/hearth/jobs/pricing-scan", { action: "approve" });
  await expect.poll(async () => (await chipOrder()).slice(0, 3), { timeout: 20_000 }).toEqual(["Bracken", "Fern", "Pip"]);
  await expect(lead).toBeFocused();
  // Touch controls take a 44px tap; phones have no /schedule chip.
  {
    const touchContext = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, serviceWorkers: "block", timezoneId: "UTC" });
    const touchTask = { id: "touch-task", actor: "bot:pip", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: new Date().toISOString(),
      operation: { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page", grantable: true, labels: ["network"] } };
    await touchContext.route("**/v1/task-approvals?**", route => route.fulfill({ json: { records: [touchTask] } }));
    await touchContext.route(url => url.pathname === "/v1/task-approvals/touch-task", route => route.fulfill({ json: { record: touchTask } }));
    const touchPage = await touchContext.newPage();
    await touchPage.goto(origin + "/bots/bracken");
    await touchPage.getByRole("textbox", { name: "Message", exact: true }).waitFor();
    assert.ok(await touchPage.evaluate(() => matchMedia("(pointer: coarse)").matches), "the phone did not report a coarse pointer");
    for (const name of ["Send", "New job"]) await assertTapArea(name, touchPage.getByRole("button", { name, exact: true }));
    await expect(touchPage.getByRole("button", { name: "New schedule", exact: true })).toBeHidden();
    await touchPage.goto(origin);
    const touchCard = touchPage.getByRole("main").getByRole("article", { name: "Pip needs your approval", exact: true });
    const touchReview = touchCard.getByRole("link", { name: "Review", exact: true });
    await assertTapArea("The card's Review", touchReview);
    await assertTapArea("The card's Ask why", touchCard.getByRole("button", { name: "Ask why", exact: true }));
    await touchReview.click();
    const touchRequest = touchPage.getByRole("main");
    await touchRequest.locator("pre").getByText("tool:web_fetch  https://example.com/prices").waitFor();
    await assertTapArea("The request's way back", touchRequest.getByRole("link", { name: "All requests", exact: true }));
    await assertTapArea("The request's Ask why", touchRequest.getByRole("button", { name: "Ask Pip why", exact: true }));
    assert.ok(await touchPage.evaluate(() => fetch("/v1/hearth/jobs", { method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ request: "touch-sample", title: "Touch notebook check", outcome: "Check the notebook [sample approval]", bot: "pip", team: "hollow", context: "", formats: [] }) }).then(r => r.ok)), "could not ask Pip for a sample request");
    await touchPage.goto(origin + "/bots/pip");
    const touchStrip = touchPage.getByRole("main").getByRole("region", { name: "Pip needs your approval", exact: true });
    for (const [role, name] of [["link", "Review"], ["button", "Ask Pip why"]]) await assertTapArea(`The strip's ${name}`, touchStrip.getByRole(role, { name, exact: true }));
    // On the sample's strip, neighbouring touch areas meet without overlapping, so a tap between Approve once and Deny can't land on both.
    const sampleStrip = touchPage.getByRole("main").getByRole("region", { name: "Pip wants to open Sample notebook", exact: true });
    const touchArea = target => target.evaluate(el => {
      const box = el.getBoundingClientRect(), before = getComputedStyle(el, "::before");
      const out = side => before.content === "none" ? 0 : Math.max(0, -parseFloat(before[side]) || 0);
      return { left: box.left - out("left"), right: box.right + out("right"), top: box.top - out("top"), bottom: box.bottom + out("bottom") };
    });
    const approveTouch = sampleStrip.getByRole("button", { name: "Approve once", exact: true }), denyTouch = sampleStrip.getByRole("button", { name: "Deny", exact: true });
    for (const [name, target] of [["Approve once", approveTouch], ["Deny", denyTouch]]) await assertTapArea(`The strip's ${name}`, target);
    const [approveArea, denyArea] = [await touchArea(approveTouch), await touchArea(denyTouch)];
    const sameRow = approveArea.top < denyArea.bottom && denyArea.top < approveArea.bottom;
    assert.ok(!sameRow || approveArea.right <= denyArea.left, `Approve once's touch area overlaps Deny's: ${JSON.stringify([approveArea, denyArea])}`);
    await denyTouch.tap();
    await sampleStrip.waitFor({ state: "detached" });
    await touchPage.goto(origin + "/jobs/new?cadence=daily");
    await touchPage.getByRole("heading", { name: "New job", level: 1, exact: true }).waitFor();
    await assertTapArea("The Once option", touchPage.locator(".hb-pill-choice label").filter({ hasText: "Once" }));
    await assertTapArea("The CSV format", touchPage.getByRole("button", { name: "CSV", exact: true }));
    await assertTapArea("The first suggestion", touchPage.getByRole("group", { name: "Try", exact: true }).getByRole("button").first());
    await assertTapArea("Watch for a change", touchPage.getByRole("link", { name: "Watch for a change", exact: true }));
    await assertTapArea("The time zone", touchPage.getByRole("combobox", { name: "Time zone", exact: true }));
    await assertTapArea("The time", touchPage.getByLabel("At", { exact: true }));
    await touchPage.getByRole("textbox", { name: "What needs doing?", exact: true }).fill("Count the stock");
    await assertTapArea("Start the schedule", touchPage.getByRole("button", { name: "Start the schedule", exact: true }));
    // A report's and a note's controls, and the way back.
    const touchReader = touchPage.getByRole("main");
    for (const [title, buttons] of [["What people keep asking us", ["Download", "Share", "More actions"]], ["Your morning brief", ["Mark unread", "Archive"]]]) {
      await touchPage.goto(origin + "/artifacts");
      await assertTapArea("The Archived filter", touchReader.getByRole("button", { name: "Archived", exact: true }));
      await touchReader.getByRole("link", { name: new RegExp(`^${title}`) }).click();
      await touchReader.getByRole("heading", { name: title, level: 1, exact: true }).waitFor();
      await assertTapArea(`${title}'s All files`, touchReader.getByRole("link", { name: "All files", exact: true }));
      for (const name of buttons) await assertTapArea(`${title}'s ${name}`, touchReader.getByRole("button", { name, exact: true }));
    }
    await touchContext.close();
  }

  await post("/v1/hearth/jobs", { request: "phone-waiting", title: "Notes from the last three supplier calls, with prices", outcome: "Check the notebook [sample approval]", bot: "fern", team: "hollow", context: "", formats: [] });
  // Phone at 390×844: the header, chips, banner and bottom bar reach every section, the command bar and a job thread, each with a 44px tap, and desktop keeps none of it.
  {
    const phoneContext = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, serviceWorkers: "block", timezoneId: "UTC" });
    const phoneTask = { id: "phone-task", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: new Date().toISOString(),
      operation: { action: "tool:web_fetch", resource: "https://example.com/rates", summary: "Open the rates page", grantable: true, labels: ["network"] } };
    const decided = [];
    await phoneContext.route("**/v1/task-approvals?**", route => route.fulfill({ json: { records: [phoneTask] } }));
    await phoneContext.route(url => url.pathname === "/v1/task-approvals/phone-task", route => route.fulfill({ json: { record: phoneTask } }));
    await phoneContext.route("**/v1/task-approvals/phone-task/decide", route => { decided.push(route.request().url()); return route.fulfill({ status: 409, json: { error: "not here" } }); });
    // The sample's waiting job names the real task routed above, so its Review goes to that request rather than the one-click sample buttons.
    await phoneContext.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch();
      const body = await response.json();
      for (const j of body.jobs ?? []) if (j.state === "waiting") j.task = phoneTask.id;
      await route.fulfill({ response, json: body });
    });
    const phonePage = await phoneContext.newPage();
    await phonePage.goto(origin + "/bots/bracken");
    await phonePage.getByRole("textbox", { name: "Message", exact: true }).waitFor();
    assert.ok(await phonePage.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "the phone chat scrolls sideways");
    const top = phonePage.locator(".hb-top");
    // Home and Jobs live in the bottom bar only, and the room's buttons share the top row, so the chat starts under 160px.
    assert.equal(await top.getByRole("group", { name: "View" }).count(), 0, "the phone header still has a view switch");
    const threadBox = await phonePage.locator(".thread").boundingBox();
    assert.ok(threadBox.y < 160, "the phone header is 160px or taller");
    assert.ok(Math.min(threadBox.y + threadBox.height, (await phonePage.locator(".composer-reveal").boundingBox()).y) - threadBox.y >= 120, "the header and composer hid the thread");
    await expect(phonePage.getByRole("heading", { name: "Bracken", level: 1 })).toHaveCount(1);
    const chips = top.getByRole("navigation", { name: "Hobs and jobs", exact: true });
    const bracken = chips.getByRole("link", { name: /^Bracken, / });
    await expect(bracken).toHaveAttribute("aria-current", "page");
    const jobChip = chips.getByRole("link", { name: /^HOB-\d+, .+, needs you, 1 request$/ }).first();
    await jobChip.waitFor({ timeout: 30_000 });
    const sections = phonePage.getByRole("navigation", { name: "Sections", exact: true });
    for (const [name, target] of [["the Bracken chip", bracken], ["the job chip", jobChip], ["the wordmark", top.getByRole("link", { name: "Hob home", exact: true })],
      ...["Home", "Jobs", "Schedules", "Files"].map(tab => [`the ${tab} tab`, sections.getByRole("link", { name: tab, exact: true })]), ["More", sections.getByRole("button", { name: "More", exact: true })]]) {
      await assertTapArea(name, target);
    }
    // One line says what waits on you; Review opens a real request's page, and decides nothing.
    const banner = phonePage.getByRole("main").locator(".hb-phone-banner");
    await expect(banner).toContainText(/^HOB-\d+ · Fern needs permission/);
    await expect(banner).toContainText(/Review$/);
    await assertTapArea("the needs-you banner", banner);
    assert.equal(await banner.evaluate(el => getComputedStyle(el.querySelector(".hb-phone-banner-text")).whiteSpace), "nowrap", "the banner wraps");
    await expect(phonePage.locator(".hb-room .hb-decision-pill")).toBeHidden();
    const composer = phonePage.getByRole("textbox", { name: "Message", exact: true }), composerBox = await composer.boundingBox();
    await banner.click();
    await phonePage.waitForURL(origin + "/approvals/phone-task");
    await phonePage.getByRole("main").locator("pre").getByText("tool:web_fetch  https://example.com/rates").waitFor();
    await phonePage.goBack();
    await banner.waitFor();
    assert.deepEqual(await composer.boundingBox(), composerBox, "coming back moved the composer");
    assert.deepEqual(decided, [], "the banner decided a request");
    await assertHobAccessibility(phonePage);
    // A job chip opens the job, which keeps its number and section.
    const number = (await jobChip.locator(".hb-chip-number").textContent()).trim();
    await jobChip.click();
    await phonePage.waitForURL(/\/threads\/[^/]+$/);
    const jobPage = phonePage.getByRole("main");
    await jobPage.getByRole("heading", { name: "What Fern has done", exact: true }).waitFor();
    await expect(jobPage.locator(".hb-job-facts").getByText(number, { exact: true })).toBeVisible();
    await expect(sections.getByRole("link", { name: "Jobs", exact: true }).and(phonePage.locator('.active[aria-current="true"]')), "a job names no section").toBeVisible();
    assert.ok(await phonePage.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "a job scrolls sideways on a phone");
    await assertTapArea("Review", jobPage.locator(".hb-job-board-record").getByRole("link", { name: "Review request", exact: true }));
    // The bar reaches Files and Schedules; More has Hobs, Settings and Search.
    for (const [tab, path, heading] of [["Files", "/artifacts", "Files"], ["Schedules", "/schedules", "Schedules"]]) {
      await sections.getByRole("link", { name: tab, exact: true }).click();
      await phonePage.waitForURL(origin + path);
      await phonePage.getByRole("heading", { name: heading, level: 1, exact: true }).waitFor();
      await expect(sections.getByRole("link", { name: tab, exact: true })).toHaveAttribute("aria-current", "page");
    }
    const more = sections.getByRole("button", { name: "More", exact: true });
    const sheet = phonePage.getByRole("dialog", { name: "More", exact: true });
    for (const [name, path, heading] of [["Hobs", "/hobs", "Hobs"], ["Settings", "/settings/delivery", "Settings"]]) {
      await more.click();
      await assertTapArea(`More's ${name}`, sheet.getByRole("link", { name, exact: true }));
      await sheet.getByRole("link", { name, exact: true }).click();
      await sheet.waitFor({ state: "detached" });
      await phonePage.waitForURL(origin + path);
      await phonePage.getByRole("heading", { name: heading, level: 1, exact: true }).waitFor();
      await expect(more).toHaveClass(/\bactive\b/);
    }
    await more.click();
    await assertTapArea("More's Search", sheet.getByRole("button", { name: "Search", exact: true }));
    await sheet.getByRole("button", { name: "Search", exact: true }).click();
    const commandBar = phonePage.getByRole("dialog", { name: "Search and commands", exact: true });
    await commandBar.getByRole("combobox", { name: "Search or ask anything", exact: true }).waitFor();
    await expect(sheet).toHaveCount(0);
    await phonePage.keyboard.press("Escape");
    await commandBar.waitFor({ state: "hidden" });
    await sections.getByRole("link", { name: "Jobs", exact: true }).click();
    await phonePage.waitForURL(origin + "/jobs");
    await phonePage.getByRole("main").getByRole("heading", { name: "Jobs", level: 1, exact: true }).waitFor();
    await expect(sections.getByRole("link", { name: "Jobs", exact: true })).toHaveAttribute("aria-current", "page");
    await sections.getByRole("link", { name: "Home", exact: true }).click();
    await phonePage.waitForURL(origin + "/");
    await sections.getByRole("link", { name: "Jobs", exact: true }).click();
    await phonePage.waitForURL(origin + "/jobs");
    // More fits the phone, and closes when the window widens.
    await more.click();
    await sheet.evaluate(el => Promise.all(el.getAnimations().map(animation => animation.finished)));
    const sheetBox = await sheet.boundingBox();
    assert.ok(sheetBox.x >= 0 && sheetBox.x + sheetBox.width <= 390, `More runs off the phone: ${JSON.stringify(sheetBox)}`);
    await phonePage.setViewportSize({ width: 1440, height: 900 });
    await phonePage.locator(".hb-header").waitFor();
    assert.equal(await phonePage.locator("dialog[open]").count(), 0, "More stayed open over the desktop page");
    const jump = phonePage.getByRole("button", { name: "Jump to job, hob or file", exact: true });
    await jump.focus();
    await expect(jump, "the page stayed inert after More closed").toBeFocused();
    // Desktop keeps its header and channel list, with none of the phone's controls.
    await phonePage.goto(origin + "/bots/bracken");
    await phonePage.locator(".hb-header").waitFor();
    for (const selector of [".hb-top", ".hb-chips", ".hb-tabbar", ".hb-phone-banner", ".hb-top-actions"]) {
      assert.equal(await phonePage.locator(selector).count(), 0, `desktop shows the phone's ${selector}`);
    }
    await phonePage.getByRole("navigation", { name: "Conversations", exact: true }).waitFor();
    await phoneContext.close();
  }

  // Every tab is wide enough to tap, and large text takes a second row that the page makes room for.
  {
    const context = await browser.newContext({ viewport: { width: 320, height: 640 }, serviceWorkers: "block", timezoneId: "UTC" });
    const page = await context.newPage();
    await page.goto(origin + "/");
    const bar = page.getByRole("navigation", { name: "Sections", exact: true });
    await bar.waitFor();
    const tabs = () => bar.evaluate(el => [...el.children].map(tab => {
      const { x, y, width, height } = tab.getBoundingClientRect();
      const words = [...tab.children].map(each => each.getBoundingClientRect());
      return { name: tab.textContent, x, y, width, height, words: Math.max(...words.map(word => word.right)) - Math.min(...words.map(word => word.left)) };
    }));
    for (const tab of await tabs()) assert.ok(tab.width >= 44 && tab.height >= 44, `${tab.name} is ${tab.width}×${tab.height}px`);
    assert.equal(new Set((await tabs()).map(tab => tab.y)).size, 1, "the tabs wrap at the usual size");
    await bar.evaluate(el => { for (const each of el.querySelectorAll("*")) each.style.fontSize = "26px"; });
    for (const tab of await tabs()) assert.ok(tab.words <= tab.width + 1, `${tab.name} spills out at twice the size`);
    await expect.poll(() => page.evaluate(() => parseFloat(getComputedStyle(document.querySelector(".hb-layout")).paddingBottom) - document.querySelector(".hb-tabbar").offsetHeight)).toBe(0);
    await context.close();
  }
});
