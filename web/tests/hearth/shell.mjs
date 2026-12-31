// The header, its menus and the channel list, on every page and at every desktop width.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertNoBreadcrumb, openSettings, shellFit, workshop } from "./workshop.mjs";

// Desktop keeps the workshop, sections and account in one header; phones keep a compact header and the rest under More.
async function assertShellControls(page, phone, needsYou) {
  const viewport = page.viewportSize();
  const onScreen = async (locator, what) => {
    const box = await locator.boundingBox();
    assert.ok(box && box.x >= 0 && box.y >= 0 && box.x + box.width <= viewport.width && box.y + box.height <= viewport.height, `${what} is off screen at ${viewport.width}px`);
  };
  // The header swaps on a media query, so it can lag the viewport change by a render.
  await page.locator(".hb-top").waitFor({ state: phone ? "visible" : "detached" });
  const header = page.locator(phone ? ".hb-top" : ".hb-header");
  await onScreen(header.getByText("Hollow Lane workshop", { exact: true }), "the workshop name");
  // A full chat shows what waits: a phone banner, else a pill.
  if (phone) {
    await onScreen(page.locator(".hb-phone-banner"), "the needs-you banner");
  } else {
    const decisions = page.locator(".hb-room .room-actions").getByRole("link", { name: `${needsYou} ${needsYou === 1 ? "decision" : "decisions"} waiting`, exact: true });
    await onScreen(decisions, "the decision pill");
    assert.equal(await decisions.getAttribute("href"), "/");
  }
  const sections = page.getByRole("navigation", { name: "Sections", exact: true });
  for (const name of phone ? ["Home", "Jobs", "Schedules", "Files"] : ["Home", "Jobs", "Schedules", "Files", "Hobs"]) {
    await onScreen(sections.getByRole("link", { name, exact: true }), `the ${name} section`);
  }
  if (phone) {
    // Phones keep Settings, the sample label and the rest under More; signing out is in Settings.
    const more = sections.getByRole("button", { name: "More", exact: true });
    await onScreen(more, "More");
    await more.click();
    const sheet = page.getByRole("dialog", { name: "More", exact: true });
    assert.equal(await sheet.getByRole("link", { name: "Settings", exact: true }).getAttribute("href"), "/settings/delivery");
    await onScreen(sheet.getByText("Sample workshop", { exact: true }), "the Sample workshop label");
    await page.keyboard.press("Escape");
    await sheet.waitFor({ state: "detached" });
    assert.ok(await more.evaluate(el => el === document.activeElement), "closing More lost focus");
    return;
  }
  await onScreen(header.getByRole("button", { name: "Jump to job, hob or file", exact: true }), "the jump field");
  const account = header.locator(".hb-account");
  const toggle = account.getByRole("button", { name: /account menu$/ });
  await onScreen(toggle, "the account menu");
  await toggle.click();
  const menu = account.locator(".hb-account-menu");
  await onScreen(menu, "the open account menu");
  assert.equal(await menu.getByRole("link", { name: "Settings", exact: true }).getAttribute("href"), "/settings/delivery");
  await expect(menu.getByRole("link", { name: "Help (opens in a new tab)", exact: true })).toHaveAttribute("rel", "noopener noreferrer");
  await onScreen(menu.getByText("Sample workshop", { exact: true }), "the Sample workshop label");
  assert.equal(await menu.getByRole("button", { name: "Sign out" }).count(), 0, "the sample workshop offered Sign out");
  await page.keyboard.press("Escape");
  await menu.waitFor({ state: "detached" });
  assert.ok(await toggle.evaluate(el => el === document.activeElement), "closing the account menu lost focus");
}

await workshop(async ({ browser, origin }) => {
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const link = (name) => page.getByRole("link", { name, exact: true });
  const onHome = page.getByRole("main").getByRole("article");
  const openChat = async () => {
    await page.goto(origin + "/bots/bracken");
    await page.getByRole("heading", { name: "Bracken", level: 1, exact: true }).waitFor();
  };
  await page.goto(origin);
  await onHome.first().waitFor();
  const workspaceNav = page.getByRole("navigation", { name: "Sections", exact: true });
  const hobsLink = workspaceNav.getByRole("link", { name: "Hobs", exact: true });
  assert.ok(await hobsLink.isVisible(), "desktop header is missing Hobs");
  assert.equal(await hobsLink.getAttribute("href"), "/hobs");
  // Counts describe their tabs rather than renaming them: Home carries the decisions waiting, Files what is unread.
  const homeLink = workspaceNav.getByRole("link", { name: "Home", exact: true }), filesLink = workspaceNav.getByRole("link", { name: "Files", exact: true });
  const needsBadge = homeLink.locator(".hb-tab-count.attention");
  await needsBadge.waitFor();
  const needsYou = Number(await needsBadge.evaluate(el => el.firstChild.textContent));
  assert.ok(needsYou > 0, "the sample has no decision waiting");
  assert.equal(await needsBadge.textContent(), `${needsYou} ${needsYou === 1 ? "needs" : "need"} you`);
  const unreadMeta = filesLink.locator(".hb-tab-count:not(.attention)");
  const unread = Number(await unreadMeta.evaluate(el => el.firstChild.textContent));
  assert.ok(unread > 0, "the sample has no unread delivery");
  assert.equal(await unreadMeta.textContent(), `${unread} unread`);
  await expect(homeLink).toHaveAccessibleDescription(`${needsYou} ${needsYou === 1 ? "needs" : "need"} you`);
  await expect(filesLink).toHaveAccessibleDescription(`${unread} unread`);
  assert.equal(await hobsLink.locator(".hb-tab-count").count(), 0, "Hobs still carries a count");
  await expect(page).toHaveTitle(`(${needsYou}) Home · Hob`);
  // Home shows the decisions themselves, so no pill repeats them.
  await expect(onHome).toHaveCount(needsYou);
  await expect(page.locator(".hb-decision-pill")).toHaveCount(0);
  // The tabs follow the brand in keyboard order.
  await link("Hob home").focus();
  const tabOrder = [];
  for (let step = 0; step < 9 && tabOrder.length < 5; step++) {
    await page.keyboard.press("Tab");
    const href = await page.evaluate(() => document.activeElement.closest(".hb-tabs") ? document.activeElement.getAttribute("href") : null);
    if (href) tabOrder.push(href);
  }
  assert.deepEqual(tabOrder, ["/", "/jobs", "/schedules", "/artifacts", "/hobs"], "the header tabs are not all reachable by keyboard");
  await openChat();
  await expect(page).toHaveTitle(`(${needsYou}) Bracken · Hob`);
  for (const [width, height, phone] of [[1440, 950, false], [1024, 950, false], [390, 844, true]]) {
    await page.setViewportSize({ width, height });
    await assertShellControls(page, phone, needsYou);
  }
  // From 661px (the narrowest desktop) to 1440px, nothing in the header, channel list or page may spill out, be covered or push the page sideways.
  for (const width of [661, 760, 900, 901, 1024, 1180, 1181, 1280, 1440]) {
    await page.setViewportSize({ width, height: 950 });
    await page.locator(".hb-top").waitFor({ state: "detached" });
    await expect(page.locator(".hb-brand .hb-workshop")).toBeVisible({ visible: width > 900 });
    const { seen, checked, problems } = await shellFit(page);
    assert.ok(checked > 0, `nothing in the chat was measured at ${width}px`);
    assert.deepEqual({ seen, problems }, { seen: { brand: 1, workshop: width > 900 ? 1 : 0, tabs: 5, counts: 2, search: 1, account: 1, hobs: 3, requests: 1, threads: 3 }, problems: [] }, `the shell overflowed at ${width}px`);
  }
  // Each section holds the same at the collapse points: 661px is the narrowest desktop, 900px moves the workshop to the account menu, 1180px shrinks the jump field.
  {
    const fitContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const fitPage = await fitContext.newPage();
    const fitSections = fitPage.getByRole("navigation", { name: "Sections", exact: true });
    // Only full chats list the hobs; other pages fill the width.
    for (const [tab, path, heading, hobs] of [["Home", "/", /\.$/, 0], ["Jobs", "/jobs", "Jobs", 0], ["Jobs", "/jobs/pricing-scan", "Competitor pricing scan", 0], ["Jobs", "/jobs/new", "New job", 0], ["Files", "/inbox/morning-note", "Your morning brief", 0], ["Schedules", "/schedules", "The week ahead", 0], ["Schedules", "/schedules/monitor", "Watch for a change", 0], ["Files", "/artifacts", "Files", 0], ["Hobs", "/hobs", "Three hobs live here", 0], ["Hobs", "/hobs/fern", "Fern", 0]]) {
      await fitPage.setViewportSize({ width: 1440, height: 950 });
      await fitPage.goto(origin + path);
      await fitPage.getByRole("main").getByRole("heading", { name: heading, level: 1, exact: true }).waitFor();
      // A page inside a section lights its tab without being it.
      const lit = ["/inbox/morning-note", "/hobs/fern", "/jobs/pricing-scan", "/jobs/new", "/schedules/monitor"].includes(path) ? "true" : "page";
      await fitSections.getByRole("link", { name: tab, exact: true }).and(fitPage.locator(`.active[aria-current="${lit}"]`)).waitFor();
      const wide = await shellFit(fitPage);
      assert.deepEqual(wide.problems, [], `the shell overflowed on ${path} at 1440px`);
      assert.deepEqual([wide.seen.brand, wide.seen.workshop, wide.seen.tabs, wide.seen.search, wide.seen.account, wide.seen.hobs ?? 0], [1, 1, 5, 1, 1, hobs], `the shell on ${path} is missing a part at 1440px`);
      for (const width of [661, 900, 1180]) {
        await fitPage.setViewportSize({ width, height: 950 });
        await expect(fitPage.locator(".hb-brand .hb-workshop")).toBeVisible({ visible: width > 900 });
        const { seen, checked, problems } = await shellFit(fitPage);
        assert.ok(checked > 0, `nothing on ${path} was measured at ${width}px`);
        assert.deepEqual({ seen, problems }, { seen: { ...wide.seen, workshop: width > 900 ? 1 : 0 }, problems: [] }, `the shell or page overflowed on ${path} at ${width}px`);
      }
    }
    await fitContext.close();
  }
  // With two workshops the switcher lists both, in the header above 900px and in the account menu from 661px to 900px, and choosing one opens its lead's chat with its roster.
  {
    const twoContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const twoPage = await twoContext.newPage();
    // The preview serves one fixed workshop and cannot create another, so a second is added to its answers here.
    await twoPage.route(url => url.pathname === "/v1/groups", async route => {
      const response = await route.fetch();
      const original = await response.json();
      await route.fulfill({ response, json: { groups: [...original.groups, { id: "other", name: "Other workshop", bots: 1, revision: 1 }] } });
    });
    await twoPage.route(url => url.pathname === "/v1/bots", async route => {
      const response = await route.fetch();
      const original = await response.json();
      await route.fulfill({ response, json: { bots: original.bots.map(b => b.id === "pip" ? { ...b, group_id: "other" } : b) } });
    });
    const banner = twoPage.getByRole("banner");
    const headerSwitcher = banner.locator(".hb-brand").getByRole("combobox", { name: "Workshop", exact: true });
    const toggle = banner.getByRole("button", { name: /account menu$/ });
    const menu = banner.locator(".hb-account-menu");
    const menuSwitcher = menu.getByRole("combobox", { name: "Workshop", exact: true });
    const roster = twoPage.getByRole("navigation", { name: "Conversations", exact: true }).locator(".hb-channel-name");
    const shows = async (coordinator, hobs) => {
      await twoPage.waitForURL(`${origin}/bots/${coordinator.toLowerCase()}`);
      await twoPage.getByRole("main").getByRole("heading", { name: coordinator, exact: true }).waitFor();
      await expect.poll(() => roster.evaluateAll(names => names.map(name => name.firstChild.textContent.trim()))).toEqual(hobs);
    };
    const workshops = ["Hollow Lane workshop", "Other workshop"];
    await twoPage.goto(origin + "/bots/bracken");
    await shows("Bracken", ["Bracken", "Fern"]);
    await expect(headerSwitcher).toBeVisible();
    assert.deepEqual(await headerSwitcher.getByRole("option").allTextContents(), workshops);
    await toggle.click();
    await menu.waitFor();
    await expect(menuSwitcher).toBeHidden();
    await twoPage.keyboard.press("Escape");
    await menu.waitFor({ state: "detached" });
    for (const [width, choice, coordinator, hobs] of [[900, "other", "Pip", ["Pip"]], [661, "hollow", "Bracken", ["Bracken", "Fern"]]]) {
      await twoPage.setViewportSize({ width, height: 950 });
      await expect(headerSwitcher).toBeHidden();
      await toggle.click();
      await expect(menuSwitcher).toBeVisible();
      assert.deepEqual(await menuSwitcher.getByRole("option").allTextContents(), workshops);
      await menuSwitcher.selectOption(choice);
      await shows(coordinator, hobs);
      if (await menu.isVisible()) await twoPage.keyboard.press("Escape");
      await menu.waitFor({ state: "detached" });
    }
    await twoPage.setViewportSize({ width: 1440, height: 950 });
    await headerSwitcher.selectOption("other");
    await shows("Pip", ["Pip"]);
    await expect(headerSwitcher).toHaveValue("other");
    await twoContext.close();
  }
  // Below 901px the workshop leaves the header for the account menu.
  await page.setViewportSize({ width: 661, height: 950 });
  const narrowAccount = page.locator(".hb-header .hb-account");
  await narrowAccount.getByRole("button", { name: /account menu$/ }).click();
  await narrowAccount.locator(".hb-account-workshop").getByText("Hollow Lane workshop", { exact: true }).waitFor({ state: "visible" });
  await page.keyboard.press("Escape");
  await page.setViewportSize({ width: 660, height: 950 });
  await page.locator(".hb-top").waitFor();
  await page.setViewportSize({ width: 1440, height: 950 });
  await openChat();
  const chatHeader = await page.locator(".hb-brand").innerText();
  // The channel list speaks each hob's status; only the one waiting on you gets the attention ring and a request count.
  const channels = page.getByRole("navigation", { name: "Conversations", exact: true });
  const railRows = await channels.getByRole("group", { name: "Hobs", exact: true }).getByRole("link").evaluateAll(rows => rows.map(row => ({
    label: row.getAttribute("aria-label"),
    ring: ["working", "attention"].find(tone => row.querySelector(".hb-ring").classList.contains(tone)) ?? "available",
    count: row.querySelector(".hb-count")?.textContent ?? "",
    role: row.querySelector(".hb-channel-role")?.textContent ?? "",
  })).map(row => ({ ...row, name: row.label.split(", ")[0], status: row.label.split(", ")[1] })));
  assert.deepEqual(railRows, [
    { label: "Bracken, available, lead", ring: "available", count: "", role: "lead", name: "Bracken", status: "available" },
    { label: "Fern, needs you, 1 request", ring: "attention", count: "1", role: "", name: "Fern", status: "needs you" },
    { label: "Pip, available", ring: "available", count: "", role: "", name: "Pip", status: "available" },
  ]);
  await expect(channels.getByRole("link", { name: "Fern, needs you, 1 request", exact: true })).toBeVisible();
  // Under the hobs each job has a thread: its number in its state's colour, its title, and its state in words for screen readers.
  const jobThreadRows = channels.getByRole("group", { name: "Job threads", exact: true });
  assert.deepEqual(await jobThreadRows.locator(".hb-thread-row").evaluateAll(rows => rows.map(row => [row.className, row.querySelector(".hb-thread-number").textContent,
    row.querySelector(".hb-thread-title").textContent, row.querySelector(".sr-only").textContent, row.getAttribute("href")])), [
    ["hb-thread-row attention", "HOB-2", "Competitor pricing scan", ", needs you, 1 request", "/threads/pricing-scan"],
    ["hb-thread-row done", "HOB-1", "What people keep asking us", ", done", "/threads/support-report"],
  ]);
  await expect(jobThreadRows.getByRole("link", { name: "All jobs", exact: true })).toHaveAttribute("href", "/jobs?time=all");
  await page.goto(origin + "/artifacts");
  // The note opened above is read, and both counts agree.
  await button(`Unread ${unread - 1}`).waitFor();
  await expect(unreadMeta).toHaveText(`${unread - 1} unread`);
  assert.equal(await page.locator(".hb-brand").innerText(), chatHeader, "the chat and Files headers differ");
  // An unknown address gets a page with a way back, and bare /settings opens the first Settings page.
  await page.goto(origin + "/no-such-page");
  const notFound = page.getByRole("region", { name: "Nothing here", exact: true });
  await notFound.getByRole("heading", { name: "Nothing here", exact: true, level: 1 }).waitFor();
  assert.equal(await notFound.getByRole("link", { name: "Go home", exact: true }).getAttribute("href"), "/");
  assert.equal(await notFound.getByRole("link", { name: "Look in Files", exact: true }).getAttribute("href"), "/artifacts");
  await assertHobAccessibility(page);
  // This page has no search bar, so its shortcut must not open one on the next page.
  await page.keyboard.press("Control+k");
  await notFound.getByRole("link", { name: "Look in Files", exact: true }).click();
  await page.getByRole("heading", { name: "Files", exact: true, level: 1 }).waitFor();
  assert.equal(await page.getByRole("dialog").count(), 0, "a shortcut pressed on the last page opened search");
  await page.goto(origin + "/settings");
  await page.waitForURL(origin + "/settings/delivery");
  await page.getByRole("heading", { name: "Settings", exact: true }).waitFor();
  await assertNoBreadcrumb(page, "Settings");
  await openChat();
  const rail = page.locator(".hb-channels");
  const workspace = page.getByRole("navigation", { name: "Sections", exact: true });
  const conversations = page.getByRole("navigation", { name: "Conversations", exact: true });
  const roster = await conversations.getByRole("link").allTextContents();
  assert.deepEqual(await conversations.locator(".hb-channel-name").evaluateAll(names => names.map(name => name.firstChild.textContent)), ["Bracken", "Fern", "Pip"]);
  const originalRail = await rail.elementHandle();
  const originalBox = await rail.boundingBox();
  // Desktop reaches Settings from the account menu in the header, not the section tabs.
  const keepsChannels = async () => {
    await assertHobAccessibility(page);
    assert.deepEqual(await conversations.getByRole("link").allTextContents(), roster);
    assert.ok(await rail.evaluate((el, original) => el === original, originalRail));
    const { x, width } = await rail.boundingBox();
    assert.deepEqual([x, width], [originalBox.x, originalBox.width]);
  };
  // Chats share the hob list, which stays put between them.
  await conversations.getByRole("link", { name: /^Fern, / }).click();
  await page.waitForURL(origin + "/bots/fern");
  await keepsChannels();
  await conversations.getByRole("link", { name: /^Bracken, / }).click();
  await page.waitForURL(origin + "/bots/bracken");
  // The greeting fades in; contrast is read once it has settled.
  await page.getByText("What's on the bench today?", { exact: true }).waitFor();
  await page.evaluate(() => Promise.allSettled(document.getAnimations().filter(animation => animation.effect.getTiming().iterations !== Infinity).map(animation => animation.finished)));
  await keepsChannels();
  // The list opens a job's page, then steps aside for it.
  await conversations.getByRole("link", { name: /Competitor pricing scan/ }).click();
  await page.waitForURL(origin + "/threads/pricing-scan");
  await page.getByRole("heading", { name: "Competitor pricing scan", level: 1, exact: true }).waitFor();
  await expect(conversations).toHaveCount(0);
  await expect(workspace.getByRole("link", { name: "Jobs", exact: true }), "a job names no section to a screen reader").toHaveAttribute("aria-current", "true");
  await page.goBack();
  await expect(conversations.getByRole("link")).toHaveText(roster);
  await openSettings(page);
  await page.waitForURL(origin + "/settings/delivery");
  await page.getByRole("heading", { name: "Settings", exact: true }).waitFor();
  await expect(workspace.locator("[aria-current]"), "a section tab claimed Settings").toHaveCount(0);
  await expect(conversations).toHaveCount(0);
  // Every other page fills the width under the header; the hob list steps aside and comes back unchanged.
  for (const [name, path] of [["Files", "/artifacts"], ["Home", "/"], ["Hobs", "/hobs"], ["Schedules", "/schedules"]]) {
    const tab = workspace.getByRole("link", { name, exact: true });
    await tab.click();
    await page.waitForURL(origin + path);
    await tab.and(page.locator('[aria-current="page"]')).waitFor();
    await expect(conversations).toHaveCount(0);
    await assertHobAccessibility(page);
  }
  await page.getByRole("button", { name: "Widen chat", exact: true }).click();
  await page.waitForURL(origin + "/bots/bracken");
  await expect(conversations.getByRole("link")).toHaveText(roster);
  await link("Hob home").click();
  await page.waitForURL(origin + "/");
  await onHome.first().waitFor();
  assert.equal(await page.getByRole("link", { name: /give a job/i }).count(), 0);
});
