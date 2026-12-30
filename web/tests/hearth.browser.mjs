import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { once } from "node:events";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { chromium } from "playwright";
import { expect } from "playwright/test";

const origin = "http://127.0.0.1:4186";
const data = await mkdtemp(join(tmpdir(), "hob-flow-"));
const server = spawn(process.env.HOB_PREVIEW_BIN || "../bin/hob-preview", ["-listen", "127.0.0.1:4186", "-data", data, "-assets", "../internal/gateway/ui/dist"], { stdio: "inherit" });
// A reply only toasts when its conversation is off screen, so the tab is reported hidden while it lands.
async function assertReplyToastClear(page, send) {
  await page.evaluate(() => Object.defineProperty(document, "visibilityState", { configurable: true, get: () => "hidden" }));
  try {
    await send();
    const toast = page.locator(".action-feedback").filter({ hasText: "Bracken replied" });
    await toast.waitFor();
    const feedback = await toast.boundingBox(), composer = await page.locator(".composer-reveal").boundingBox();
    assert.ok(feedback.y + feedback.height <= composer.y || feedback.y >= composer.y + composer.height, "reply toast covered the composer or its hint");
  } finally {
    await page.evaluate(() => delete document.visibilityState);
  }
}
// Checks the whole Hearth by default; a scope narrows it, for example to an open modal that leaves the rest inert.
async function assertHobAccessibility(page, scope = ".hb") {
  await page.locator(scope).evaluate(el => Promise.all(el.getAnimations({ subtree: true })
    .filter(animation => animation.effect.getTiming().iterations !== Infinity)
    .map(animation => animation.finished.catch(() => {}))));
  await page.keyboard.press("Tab");
  const failures = await page.evaluate(scope => {
    const failures = [];
    const rgb = value => value.match(/[\d.]+/g).map(Number);
    const luminance = channels => channels.slice(0, 3).reduce((sum, channel, i) => {
      const c = channel / 255;
      return sum + [0.2126, 0.7152, 0.0722][i] * (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4);
    }, 0);
    const contrast = (a, b) => {
      const x = luminance(a), y = luminance(b);
      return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
    };
    const background = el => {
      const c = rgb(getComputedStyle(el).backgroundColor);
      if (c.length < 4 || c[3] === 1) return c;
      const parent = el.parentElement ? background(el.parentElement) : [255, 255, 255];
      return c.slice(0, 3).map((channel, i) => channel * c[3] + parent[i] * (1 - c[3]));
    };
    for (const el of document.querySelectorAll(`${scope} *`)) {
      if (!el.checkVisibility({ visibilityProperty: true }) || el.closest(".sr-only")) continue;
      const text = [...el.childNodes].filter(n => n.nodeType === Node.TEXT_NODE).map(n => n.textContent).join("").trim();
      if (!text) continue;
      const style = getComputedStyle(el), size = parseFloat(style.fontSize);
      const label = `${el.className}: ${text.slice(0, 45)}`;
      const eyebrow = size >= 11 && style.textTransform === "uppercase" && parseFloat(style.letterSpacing) > 0;
      if (size < 12 && !eyebrow) failures.push(`${label}: ${size}px`);
      const minimum = el.matches(".ev-dot") || size >= 24 || size >= 18.66 && Number(style.fontWeight) >= 700 ? 3 : 4.5;
      if (contrast(rgb(style.color), background(el)) < minimum) failures.push(`${label}: text contrast`);
      for (let parent = el; parent?.closest(".hb"); parent = parent.parentElement) {
        if (Number(getComputedStyle(parent).opacity) < 1) failures.push(`${label}: faded text`);
      }
    }
    for (const el of document.querySelectorAll(`${scope} :is(a[href], button, input:not([type="hidden"]), select, textarea, summary, [tabindex="0"]):not(:disabled)`)) {
      if (!el.checkVisibility({ visibilityProperty: true })) continue;
      el.focus();
      const style = getComputedStyle(el);
      if (!el.matches(":focus-visible") || style.outlineStyle === "none" || parseFloat(style.outlineWidth) < 2) {
        failures.push(`${el.className}: missing keyboard focus`);
      } else if (contrast(rgb(style.outlineColor), background(el.parentElement)) < 3) {
        failures.push(`${el.className}: focus contrast`);
      }
    }
    return failures;
  }, scope);
  assert.deepEqual(failures, [], `Hob accessibility at ${page.url()}${scope === ".hb" ? "" : ` in ${scope}`}`);
}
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
  // From 1280px the Today panel sits beside the chat and carries the decisions, so the header pill steps aside.
  if (viewport.width >= 1280) {
    const today = page.getByRole("complementary", { name: "Today", exact: true });
    await onScreen(today.getByRole("heading", { name: "Needs you", exact: true }), "the Today panel's Needs you");
    assert.equal(await page.locator(".hb-room .room-actions .hb-decision-pill").count(), 0, "the decision pill repeats the Today panel");
  } else if (phone) {
    await onScreen(page.locator(".hb-phone-banner"), "the needs-you banner");
  } else {
    const decisions = page.locator(".hb-room .room-actions").getByRole("link", { name: `${needsYou} ${needsYou === 1 ? "decision" : "decisions"} waiting`, exact: true });
    await onScreen(decisions, "the decision pill");
    assert.equal(await decisions.getAttribute("href"), "/inbox?filter=needs");
  }
  const sections = page.getByRole("navigation", { name: "Sections", exact: true });
  for (const name of phone ? ["Chat", "Board", "Inbox", "Schedules"] : ["Chat", "Board", "Inbox", "Schedules", "Files", "Team"]) {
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
// Measures how far a tap still lands on the target from its centre, overhangs included, and needs 44px each way.
async function assertTapArea(name, target) {
  await target.evaluate(el => el.scrollIntoView({ block: "center" }));
  const area = await target.evaluate(el => {
    const box = el.getBoundingClientRect(), x = box.x + box.width / 2, y = box.y + box.height / 2;
    const reach = (dx, dy) => { let step = 0; while (step < 40 && el.contains(document.elementFromPoint(x + dx * (step + 0.5), y + dy * (step + 0.5)))) step += 0.5; return step; };
    return { width: reach(-1, 0) + reach(1, 0), height: reach(0, -1) + reach(0, 1) };
  });
  assert.ok(area.width >= 44 && area.height >= 44, `${name} can be tapped across only ${area.width}×${area.height}px on a touch screen`);
}
// Counts what the desktop header and channel list show, and lists anything there or in the page that spills out, is covered or scrolls sideways.
async function shellFit(page) {
  return page.evaluate(() => {
    const seen = {}, problems = [];
    const outside = (box, bounds) => box.left < bounds.left - 0.5 || box.right > bounds.right + 0.5 || box.top < bounds.top - 0.5 || box.bottom > bounds.bottom + 0.5;
    const regions = {
      header: [".hb-header", { brand: ".hb-wordmark", workshop: ".hb-brand .hb-workshop", tabs: ".hb-tabs a", counts: ".hb-tab-count", search: ".hb-search", account: ".hb-account-toggle" }],
      channels: [".hb-channels", { hobs: ".hb-channel-group > a:not(.hb-channel-link)", requests: ".hb-channel-group .hb-count", threads: ".hb-thread-group a" }],
    };
    for (const [region, [root, parts]] of Object.entries(regions)) {
      const container = document.querySelector(root);
      if (!container) continue;
      const bounds = container.getBoundingClientRect();
      if (bounds.left < -0.5 || bounds.right > innerWidth + 0.5) problems.push(`the ${region} is wider than the window`);
      for (const [part, selector] of Object.entries(parts)) {
        const shown = [...container.querySelectorAll(selector)].filter(el => el.checkVisibility());
        seen[part] = shown.length;
        for (const el of shown) {
          const box = el.getBoundingClientRect(), name = `${part} "${el.textContent.trim()}"`;
          if (outside(box, bounds)) problems.push(`${name} spills out of the ${region}`);
          if (outside(box, el.parentElement.getBoundingClientRect()) && getComputedStyle(el.parentElement).overflow !== "visible") problems.push(`${name} is clipped by its container`);
          if (!el.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2))) problems.push(`${name} is covered at its centre`);
        }
      }
    }
    // Page content may scroll inside its own scroller, but must not be cut off at the edge of main, which clips sideways overflow.
    const main = document.querySelector("main"), mainBox = main.getBoundingClientRect();
    const scrolled = el => { for (let up = el.parentElement; up && up !== main; up = up.parentElement) if (/auto|scroll/.test(getComputedStyle(up).overflowX)) return true; return false; };
    let checked = 0;
    for (const el of main.querySelectorAll("*")) {
      if (!el.checkVisibility({ visibilityProperty: true })) continue;
      const box = el.getBoundingClientRect();
      if (box.width <= 1 || box.height <= 1 || scrolled(el)) continue;
      checked++;
      if (box.left < mainBox.left - 0.5 || box.right > mainBox.right + 0.5) problems.push(`${el.tagName.toLowerCase()} "${el.textContent.trim().slice(0, 40)}" spills out of the page`);
    }
    if (document.documentElement.scrollWidth > document.documentElement.clientWidth) problems.push("the page scrolls sideways");
    return { seen, checked, problems };
  });
}
let browser;
try {
  for (let attempt = 0; ; attempt++) {
    try { if ((await fetch(origin)).ok) break; } catch { /* booting */ }
    if (attempt > 90 || server.exitCode !== null) throw new Error("Hob preview did not start");
    await new Promise(r => setTimeout(r, 100));
  }
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN || undefined, args: ["--no-sandbox"] });
  // Every page records Content-Security-Policy refusals; the console's policy must not block its own app.
  const cspViolations = [];
  const openPage = browser.newPage.bind(browser);
  browser.newPage = async options => {
    const opened = await openPage(options);
    opened.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${opened.url()}: ${message.text()}`);
    });
    return opened;
  };
  // The Settings time zone starts as the browser's, and the sample clock replies in the saved zone, so the zone is pinned.
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  page.setDefaultTimeout(18000);
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  const button = (name) => page.getByRole("button", { name, exact: true });
  const link = (name) => page.getByRole("link", { name, exact: true });
  // Desktop reaches Settings through the account menu in the header.
  const openSettings = async () => {
    await page.locator(".hb-header .hb-account").getByRole("button", { name: /account menu$/ }).click();
    await page.locator(".hb-account-menu").getByRole("link", { name: "Settings", exact: true }).click();
  };
  const switchAccount = async (name) => {
    const reloaded = page.waitForEvent("framenavigated", frame => frame === page.mainFrame());
    await button(name).click();
    await reloaded;
    await page.getByRole("heading", { name: "Settings", exact: true }).waitFor();
  };
  // Top-level pages are reached from the header, so they carry no breadcrumb; their sub-pages keep one.
  const assertNoBreadcrumb = async (section) =>
    assert.equal(await page.locator('nav[aria-label="Breadcrumb"]').count(), 0, `${section} shows a breadcrumb`);

  await page.route("**/v1/hearth/daily-agenda?**", route => route.fulfill({ json: { complete: true, timezone: "UTC", events: [
    { title: "Workshop planning", start: new Date().toISOString(), allDay: false, calendar: "Work", link: "https://calendar.google.com/calendar/event?eid=example" },
  ] } }));
  let demoGitHubRequests = 0;
  await page.route("**/v1/github", route => {
    demoGitHubRequests++;
    return route.fulfill({ status: 404, json: { error: "disabled" } });
  });
  await page.goto(origin);
  await page.getByRole("heading", { name:"Bracken", exact:true }).waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth), "main chat overflows horizontally at 1440×900");
  const workspaceNav = page.getByRole("navigation", { name: "Sections", exact: true });
  const hobsLink = workspaceNav.getByRole("link", { name: "Team", exact: true });
  assert.ok(await hobsLink.isVisible(), "desktop header is missing Team");
  assert.equal(await hobsLink.getAttribute("href"), "/hobs");
  // Counts describe their tabs rather than renaming them: Inbox carries both decisions waiting and unread deliveries.
  const inboxLink = workspaceNav.getByRole("link", { name: "Inbox", exact: true });
  const needsBadge = inboxLink.locator(".hb-tab-count.attention");
  await needsBadge.waitFor();
  const needsYou = Number(await needsBadge.evaluate(el => el.firstChild.textContent));
  assert.ok(needsYou > 0, "the sample has no decision waiting");
  assert.equal(await needsBadge.textContent(), `${needsYou} ${needsYou === 1 ? "needs" : "need"} you`);
  const unreadMeta = inboxLink.locator(".hb-tab-count:not(.attention)");
  const unread = Number(await unreadMeta.evaluate(el => el.firstChild.textContent));
  assert.ok(unread > 0, "the sample has no unread delivery");
  assert.equal(await unreadMeta.textContent(), `${unread} unread`);
  await expect(inboxLink).toHaveAccessibleDescription(`${needsYou} ${needsYou === 1 ? "needs" : "need"} you ${unread} unread`);
  assert.equal(await hobsLink.locator(".hb-tab-count").count(), 0, "Team still carries a count");
  await expect(page).toHaveTitle(`(${needsYou}) Hob`);
  // The tabs follow the brand in keyboard order.
  await link("Hob home").focus();
  const tabOrder = [];
  for (let step = 0; step < 9 && tabOrder.length < 6; step++) {
    await page.keyboard.press("Tab");
    const href = await page.evaluate(() => document.activeElement.closest(".hb-tabs") ? document.activeElement.getAttribute("href") : null);
    if (href) tabOrder.push(href);
  }
  assert.deepEqual(tabOrder, ["/", "/board", "/inbox", "/schedules", "/artifacts", "/hobs"], "the header tabs are not all reachable by keyboard");
  for (const [width, height, phone] of [[1440, 950, false], [390, 844, true]]) {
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
    assert.deepEqual({ seen, problems }, { seen: { brand: 1, workshop: width > 900 ? 1 : 0, tabs: 6, counts: 2, search: 1, account: 1, hobs: 3, requests: 1, threads: 3 }, problems: [] }, `the shell overflowed at ${width}px`);
  }
  // Each section holds the same at the collapse points: 661px is the narrowest desktop, 900px moves the workshop to the account menu, 1180px shrinks the jump field.
  {
    const fitContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const fitPage = await fitContext.newPage();
    fitPage.on("pageerror", e => errors.push(e.message));
    fitPage.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${fitPage.url()}: ${message.text()}`);
    });
    const fitSections = fitPage.getByRole("navigation", { name: "Sections", exact: true });
    // Only Chat and job threads list the hobs; every other page fills the width under the header.
    for (const [tab, path, heading, hobs] of [["Board", "/board", "Board", 0], ["Inbox", "/inbox", "Inbox", 0], ["Schedules", "/schedules", "A rhythm for your Hobs.", 0], ["Files", "/artifacts", "Files", 0], ["Team", "/hobs", "Your team", 0]]) {
      await fitPage.setViewportSize({ width: 1440, height: 950 });
      await fitPage.goto(origin + path);
      await fitPage.getByRole("main").getByRole("heading", { name: heading, level: 1, exact: true }).waitFor();
      await fitSections.getByRole("link", { name: tab, exact: true }).and(fitPage.locator('[aria-current="page"]')).waitFor();
      const wide = await shellFit(fitPage);
      assert.deepEqual(wide.problems, [], `the shell overflowed on ${path} at 1440px`);
      assert.deepEqual([wide.seen.brand, wide.seen.workshop, wide.seen.tabs, wide.seen.search, wide.seen.account, wide.seen.hobs ?? 0], [1, 1, 6, 1, 1, hobs], `the shell on ${path} is missing a part at 1440px`);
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
  // A first visit leads with something to try: the example sits under the greeting, and Fern's request does not outrank it.
  {
    const firstContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const firstPage = await firstContext.newPage();
    firstPage.on("pageerror", e => errors.push(e.message));
    await firstPage.goto(origin);
    const opening = firstPage.locator(".opening");
    await expect(opening.getByText("What's on the bench today?")).toBeVisible();
    await expect(opening.getByRole("group", { name: "Suggestions" }).getByRole("button", { name: "Try an example", exact: true })).toBeVisible();
    await expect(opening).not.toContainText("current time");
    // A typed draft hides the chips, so one click cannot replace it.
    const firstMessage = firstPage.getByRole("textbox", { name: "Message" });
    await firstMessage.fill("My own words");
    assert.equal(await firstPage.getByRole("button", { name: "Try an example", exact: true }).count(), 0, "a starter could replace the typed draft");
    await firstMessage.fill("");
    await expect(opening.getByRole("button", { name: "Try an example", exact: true })).toBeVisible();
    const approve = firstPage.getByRole("complementary", { name: "Today", exact: true }).getByRole("button", { name: "Approve once", exact: true });
    await expect(approve).toBeVisible();
    await expect(approve).not.toHaveClass(/\bprimary\b/);
    // With no schedules, three examples come first and the heartbeat explanation is one click away.
    await firstPage.goto(origin + "/schedules");
    const examples = firstPage.getByRole("region", { name: "Start with an example", exact: true });
    await expect(examples.getByRole("listitem")).toHaveCount(3);
    assert.equal(await firstPage.getByRole("region", { name: "Recurring jobs", exact: true }).count(), 0, "an empty schedule table is shown");
    const about = firstPage.locator(".hb-schedule-about");
    await expect(about).not.toHaveAttribute("open");
    await expect(about.getByRole("heading", { name: "The Hearth’s heartbeat" })).toBeHidden();
    await assertHobAccessibility(firstPage);
    // An example brings its cadence with it, so the weekly one saves as weekly.
    await examples.getByRole("link", { name: "Use Weekly GitHub summary", exact: true }).click();
    await firstPage.waitForURL(url => url.pathname === "/schedules/new");
    await expect(firstPage.locator("#hb-title")).toHaveValue("Weekly GitHub summary");
    await expect(firstPage.locator("#hb-outcome")).toHaveValue(/^Summarise this week's pull requests/);
    await expect(firstPage.getByRole("radio", { name: "Weekly", exact: true })).toBeChecked();
    let savedSchedule;
    await firstPage.route("**/v1/hearth/schedules", route => {
      if (route.request().method() !== "POST") return route.continue();
      savedSchedule = route.request().postDataJSON();
      return route.fulfill({ status: 409, json: { error: "not saved in this test" } });
    });
    await firstPage.getByRole("button", { name: "Create schedule", exact: true }).click();
    await expect.poll(() => savedSchedule?.cadence).toBe("weekly");
    assert.equal(savedSchedule.title, "Weekly GitHub summary");
    // A chip under the job field changes only the text, so a chosen cadence and its days stay.
    await firstPage.getByRole("radio", { name: "Custom", exact: true }).check();
    await firstPage.getByRole("button", { name: "Tuesday", exact: true }).click();
    await firstPage.getByRole("button", { name: "Support queue digest", exact: true }).click();
    await expect(firstPage.locator("#hb-title")).toHaveValue("Support queue digest");
    await expect(firstPage.getByRole("radio", { name: "Custom", exact: true })).toBeChecked();
    await expect(firstPage.getByRole("button", { name: "Tuesday", exact: true })).toHaveAttribute("aria-pressed", "true");
    await firstContext.close();
  }
  // With two workshops the switcher lists both, in the header above 900px and in the account menu from 661px to 900px, and choosing one switches the roster.
  {
    const twoContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const twoPage = await twoContext.newPage();
    twoPage.on("pageerror", e => errors.push(e.message));
    twoPage.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${twoPage.url()}: ${message.text()}`);
    });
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
      await twoPage.getByRole("main").getByRole("heading", { name: coordinator, exact: true }).waitFor();
      await expect.poll(() => roster.evaluateAll(names => names.map(name => name.firstChild.textContent.trim()))).toEqual(hobs);
    };
    const workshops = ["Hollow Lane workshop", "Other workshop"];
    await twoPage.goto(origin);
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
  await page.reload();
  await page.getByRole("heading", { name: "Bracken", exact: true }).waitFor();
  const homeHeader = await page.locator(".hb-brand").innerText();
  // The header's line under the name opens with the lead hob's role.
  const homeRole = await page.locator(".hb-room .room-head .meta").textContent();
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
  await expect(jobThreadRows.getByRole("link", { name: "All jobs", exact: true })).toHaveAttribute("href", "/threads");
  await page.goto(origin + "/inbox");
  await button(`Needs you · ${needsYou}`).waitFor();
  assert.equal(await page.locator(".hb-brand").innerText(), homeHeader, "Home and Inbox headers differ");
  await button(`Unread · ${unread}`).waitFor();
  await page.goto(origin + "/hobs");
  await page.getByRole("heading", { name: "Your team", level: 1, exact: true }).waitFor();
  // Chat and the Team cards word a hob's role the same way, and the cards agree with the channel list on each status.
  const rosterRows = await page.getByRole("main").getByRole("article").evaluateAll(cards => Object.fromEntries(cards.map(card => [
    card.querySelector("h2").textContent,
    { role: card.querySelector("h2 + p").textContent, status: card.querySelector(".hb-team-chip").textContent },
  ])));
  assert.ok(homeRole.startsWith(rosterRows.Bracken.role), `chat says "${homeRole}", the Team card "${rosterRows.Bracken.role}"`);
  assert.deepEqual(Object.keys(rosterRows).sort(), railRows.map(row => row.name).sort());
  for (const { name, status } of railRows) assert.equal(rosterRows[name].status.toLowerCase(), status, `channel list and Team card disagree on ${name}`);
  for (const name of ["Bracken", "Pip"]) {
    await page.getByRole("article", { name, exact: true }).getByText("Available", { exact: true }).waitFor();
  }
  await page.goto(origin);
  assert.ok(await button("Send").isDisabled());
  // The composer's shortcuts open the schedule builder rather than writing a command chat would not understand.
  const newSchedule = button("New schedule");
  assert.equal(await newSchedule.innerText(), "/schedule");
  assert.equal(await button("New job").innerText(), "/job");
  await newSchedule.click();
  await page.getByRole("heading", { name: "What should be ready when you return?", exact: true }).waitFor();
  assert.equal(new URL(page.url()).pathname, "/schedules/new");
  await page.goBack();
  await page.getByRole("textbox", { name: "Message" }).waitFor();
  assert.equal(await page.getByRole("textbox", { name: "Message" }).inputValue(), "");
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
  // Nothing has been saved yet, so a browser elsewhere is offered its own zone rather than a seeded one.
  const chicago = await browser.newPage({ serviceWorkers: "block", timezoneId: "America/Chicago" });
  chicago.on("pageerror", e => errors.push(e.message));
  await chicago.goto(origin + "/settings/delivery");
  await expect(chicago.getByRole("combobox", { name: "Time zone", exact: true })).toHaveValue("America/Chicago");
  await chicago.close();
  await openSettings();
  const quietHours = page.getByRole("switch", { name: "Quiet hours", exact: true });
  await quietHours.waitFor();
  if (await quietHours.isChecked()) await quietHours.click();
  assert.equal(await page.getByLabel("Quiet from", { exact: true }).count(), 0);
  assert.equal(await page.getByLabel("Quiet until", { exact: true }).count(), 0);
  // The time zone has its own row; Quiet hours only holds the quiet times.
  const timezone = page.locator("section.hb-timezone-line").getByRole("combobox", { name: "Time zone", exact: true });
  assert.equal(await timezone.evaluate(el => el.tagName), "SELECT");
  assert.equal(await timezone.inputValue(), "UTC");
  await expect(timezone).toHaveAccessibleDescription("Schedules and quiet hours follow this zone.");
  // Quiet hours is its switch row plus the quiet-time fields under it, where the time zone used to sit.
  const quietBox = page.locator("section.hb-pref-line:has(#quiet-hours-label), .hb-quiet-fields");
  assert.equal(await page.getByText("Always on", { exact: true }).evaluate(el => el.classList.contains("hb-badge")), false);
  await quietHours.click();
  assert.ok(await quietHours.isChecked());
  await quietBox.getByLabel("Quiet from", { exact: true }).waitFor();
  assert.equal(await quietBox.getByRole("combobox").count(), 0, "Quiet hours still holds the time zone");
  await page.getByLabel("Quiet from", { exact: true }).fill("21:30");
  await page.getByLabel("Quiet until", { exact: true }).fill("06:30");
  await button("Save preferences").click();
  await page.getByRole("status").filter({ hasText: "Preferences saved." }).waitFor();
  await page.reload();
  assert.ok(await quietHours.isChecked());
  assert.equal(await page.getByLabel("Quiet from", { exact: true }).inputValue(), "21:30");
  assert.equal(await page.getByLabel("Quiet until", { exact: true }).inputValue(), "06:30");
  await quietHours.click();
  await button("Save preferences").click();
  await page.getByRole("status").filter({ hasText: "Preferences saved." }).waitFor();
  await page.reload();
  assert.equal(await quietHours.isChecked(), false);
  assert.equal(await page.getByLabel("Quiet from", { exact: true }).count(), 0);
  assert.equal(await page.getByLabel("Quiet until", { exact: true }).count(), 0);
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
  await assertNoBreadcrumb("Settings");

  const demoGitHub = page.getByRole("region", { name: "GitHub connection" });
  await demoGitHub.getByText("Not connected", { exact: true }).waitFor();
  await demoGitHub.getByText("Available in a live workshop", { exact: true }).waitFor();
  assert.equal(await demoGitHub.getByRole("button").count(), 0);
  assert.equal(demoGitHubRequests, 0);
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
  await openSettings();
  await showToday.check();
  await link("Hob home").click();
  await today.waitFor();
  const longBrief = "Summarise the support queue. " + "手順".repeat(1600) + " Keep the closing constraint.";
  const workspaceSource = url => url.pathname === "/v1/hearth";
  await page.route(workspaceSource, async route => {
    const response = await route.fetch();
    const snapshot = await response.json();
    snapshot.canSaveSkill = true;
    snapshot.jobs = snapshot.jobs.map(job => job.id === "support-report" ? { ...job, outcome: longBrief } : job);
    await route.fulfill({ response, json: snapshot });
  });
  await page.route("**/v1/hearth/teach-skill/support-report", async route => {
    assert.equal(route.request().postDataJSON().steps, "Check each source and cite it.");
    await route.fulfill({ json: { id: "skill:example", reviewPath: "/learned" } });
  });
  await page.goto(origin + "/jobs/support-report");
  await button("Save as a skill").click();
  const draft = page.getByLabel("Reusable steps");
  assert.ok((await draft.inputValue()).endsWith(longBrief));
  await page.getByRole("alert").filter({ hasText: /Shorten these instructions/ }).waitFor();
  assert.ok(await button("Save skill draft").isDisabled());
  await draft.fill("Check each source and cite it.");
  await button("Save skill draft").click();
  await page.waitForURL(origin + "/learned");
  await page.goto(origin + "/jobs/support-report");
  await link("Save as a routine").click();
  const routineDraft = await page.getByLabel("The job", { exact: true }).inputValue();
  assert.equal(routineDraft, longBrief);
  assert.ok(await page.getByRole("radio", { name: /^Pip/ }).isChecked());
  await page.unroute(workspaceSource);
  await page.goto(origin);
  await page.getByRole("heading", { name:"Bracken", exact:true }).waitFor();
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
  // Chat and job threads share the hob list, which stays put between them.
  await conversations.getByRole("link", { name: "All jobs", exact: true }).click();
  await page.waitForURL(origin + "/threads");
  await keepsChannels();
  await workspace.getByRole("link", { name: "Chat", exact: true }).click();
  await page.waitForURL(origin + "/");
  // The greeting fades in; contrast is read once it has settled.
  await page.getByText("What's on the bench today?", { exact: true }).waitFor();
  await page.evaluate(() => Promise.allSettled(document.getAnimations().filter(animation => animation.effect.getTiming().iterations !== Infinity).map(animation => animation.finished)));
  await keepsChannels();
  await openSettings();
  await page.waitForURL(origin + "/settings/delivery");
  await page.getByRole("heading", { name: "Settings", exact: true }).waitFor();
  await expect(workspace.locator('[aria-current="page"]'), "a section tab claimed Settings").toHaveCount(0);
  await expect(conversations).toHaveCount(0);
  // Every other page fills the width under the header; the hob list steps aside and comes back unchanged.
  for (const [name, path] of [["Files", "/artifacts"], ["Inbox", "/inbox"], ["Team", "/hobs"], ["Schedules", "/schedules"]]) {
    const tab = workspace.getByRole("link", { name, exact: true });
    await tab.click();
    await page.waitForURL(origin + path);
    await tab.and(page.locator('[aria-current="page"]')).waitFor();
    await expect(conversations).toHaveCount(0);
    await assertHobAccessibility(page);
  }
  await workspace.getByRole("link", { name: "Chat", exact: true }).click();
  await page.waitForURL(origin + "/");
  await expect(conversations.getByRole("link")).toHaveText(roster);
  await link("Hob home").click();
  await page.getByRole("heading", { name:"Bracken", exact:true }).waitFor();
  assert.equal(await page.getByRole("link", { name: /give a job/i }).count(), 0);
  const message = page.getByRole("textbox", {name:"Message"});
  const clockReplies = page.getByText(/^It’s \d{2}:\d{2} \(UTC\)\.$/);
  await message.fill("Ask fern to research what time it is right now");
  await assertReplyToastClear(page, async () => {
    await button("Send").click();
    await clockReplies.nth(0).waitFor();
  });
  await message.fill("Why are you looking in them? Just need the time, like the time now");
  await button("Send").click();
  await clockReplies.nth(1).waitFor();
  assert.equal(await page.getByRole("article", { name: "Live job", exact: true }).count(), 0);
  await message.fill("Ask Fern to research air fares for my holiday");
  await button("Send").click();
  await page.getByText(/This workshop is a scripted preview with no model connected\./).waitFor();
  assert.equal(await page.getByRole("article", { name: "Live job", exact: true }).count(), 0);
  // Nothing suggests asking for the time; the answers to first questions are covered by the hearth package's tests.
  assert.equal(await page.getByText(/current time/i).count(), 0, "the sample still suggests asking for the time");
  const longResultTail = "The original notebook entry includes an unconfirmed date.";
  let fullResultReads = 0;
  await page.route(url => url.pathname === "/v1/activity", async route => {
    const response = await route.fetch();
    const body = await response.json();
    for (const item of body.items ?? []) {
      if (item.recipient === "pip" && item.origin_turn_id && item.status === "done") {
        item.result = "This is only the activity summary.";
        item.truncated_fields = ["result"];
      }
    }
    await route.fulfill({ response, json: body });
  });
  await page.route("**/v1/inbox/pip/*", async route => {
    const response = await route.fetch();
    const item = await response.json();
    if (item.origin_turn_id && item.status === "done") {
      fullResultReads++;
      item.result += "\n\n" + "Evidence from the notes. ".repeat(100) + "\n\n" + longResultTail;
    }
    await route.fulfill({ response, json: item });
  });
  await button("Try an example").click();
  // Responses that would show the example finished wait until the progress checks are done, so those checks never race the turn's few seconds.
  let exampleTurn, releaseFinish;
  const finishHeld = new Promise(resolve => { releaseFinish = resolve; });
  const finishing = url => url.pathname === "/v1/activity" || /^\/v1\/chat-turns(\/[^/]+)?$/.test(url.pathname);
  await page.route(finishing, async route => {
    if (route.request().method() !== "GET") return route.fallback();
    const response = await route.fetch();
    const body = await response.json().catch(() => undefined);
    const turn = body?.turn ?? body;
    const finished = exampleTurn && (turn?.id === exampleTurn ? turn.state !== "running"
      : (body?.items ?? []).some(item => item.origin_turn_id === exampleTurn && item.recipient === "pip" && item.status === "done"));
    if (!finished) return body === undefined ? route.fulfill({ response }) : route.fulfill({ response, json: body });
    await finishHeld;
    await route.fallback();
  });
  const sending = request => { if (request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns") exampleTurn = request.postDataJSON().id; };
  page.on("request", sending);
  await button("Send").click();
  await expect.poll(() => exampleTurn).toBeTruthy();
  page.off("request", sending);
  // Fern's transcript is temporarily unavailable on the first visit. The
  // retained turn can still finish, and a later transcript read must merge it.
  const fernHistory = /\/v1\/sessions\/bot(?:%3A|:)fern\?chat=1$/i;
  await page.route(fernHistory, route => route.fulfill({status:503,body:'temporarily unavailable'}));
  const job = page.getByRole("article", { name: "Live job", exact: true });
  const handoff = job.getByRole("link", { name: /Open Fern’s step/ });
  await job.getByRole("status").getByText("Working", { exact: true }).waitFor();
  const originalJob = await job.elementHandle();
  const jobID = await job.getAttribute("data-job-id");
  // The steps sit in the closed Job details, so count them in the page rather than the accessibility tree.
  assert.equal(await job.locator(".hb-live-job-steps > li").count(), 2);
  const workingHeight = (await job.boundingBox()).height;
  // Bracken reports progress on the example's turn: the card names him and his step, fills the running segment, and his hob row repeats it.
  const report = job.locator(".hb-live-job-summary .hb-progress-note");
  await expect(report.locator("strong")).toHaveText("Bracken");
  await expect(report.locator("bdi")).toHaveText(/^(Fern is checking the workshop notebook|Pip is summarising what the team needs)$/);
  await expect(report).toContainText(/· updated \d+s ago$/);
  await expect(job.locator(".hb-live-job-line")).toHaveText(/^Step [12] of 2 · (30|70)% · /);
  // The percent is a share of the whole job: the filled part of the segments matches it, read in one go so a newer report cannot land between the two.
  const fill = await job.evaluate(card => {
    const stated = Number(card.querySelector(".hb-live-job-line").textContent.match(/ · (\d+)% · /)[1]);
    const segments = [...card.querySelectorAll(".hb-live-job-segments i")].map(el => ({ width: el.getBoundingClientRect().width, share: el.hasAttribute("data-fill") ? parseFloat(getComputedStyle(el).backgroundSize) / 100 : 0 }));
    return { stated, share: 100 * segments.reduce((sum, s) => sum + s.width * s.share, 0) / segments.reduce((sum, s) => sum + s.width, 0) };
  });
  assert.ok(Math.abs(fill.share - fill.stated) <= 2, `the segments fill ${fill.share.toFixed(1)}% of the track for a stated ${fill.stated}%`);
  await expect(page.getByRole("navigation", { name: "Conversations", exact: true }).getByRole("link", { name: "Bracken, working, lead", exact: true }))
    .toHaveAccessibleDescription(/^Working · (Fern is checking the workshop notebook|Pip is summarising what the team needs) (30|70)%$/);
  releaseFinish();
  await job.getByRole("status").getByText("Ready to read", { exact: true }).waitFor();
  assert.equal(await report.count(), 0, "a finished job still shows its last progress report");
  await page.unroute(finishing);
  // The card keeps its height when the work finishes, so the thread does not jump.
  assert.ok(Math.abs((await job.boundingBox()).height - workingHeight) <= 1, `the job card changed height from ${workingHeight}px when work finished`);
  assert.ok(await job.evaluate((el, original) => el === original, originalJob), "the job card was replaced when work finished");
  await page.getByText(/Fern checked the notebook and Pip pulled the findings together/).waitFor();
  await page.waitForFunction(() => {
    const thread = document.querySelector(".thread");
    return thread && thread.scrollHeight - thread.clientHeight - thread.scrollTop < 2;
  }, null, { timeout: 5000 }).catch(async () => assert.fail("the thread did not follow Bracken's reply: " + await page.evaluate(() => { const t = document.querySelector(".thread"); return `top=${t?.scrollTop} max=${t && t.scrollHeight - t.clientHeight} threads=${document.querySelectorAll(".thread").length} url=${location.href}`; })));
  assert.equal(fullResultReads, 0, "closed job details fetched a full result");
  await job.getByText("Job details", { exact: true }).click();
  await handoff.click();
  await page.getByRole("heading",{name:"Fern",exact:true}).waitFor();
  const exchange = page.getByRole("link",{name:/Asked by Bracken/});
  await exchange.waitFor();
  await exchange.locator('svg[aria-hidden="true"]').waitFor();
  await page.getByRole("textbox",{name:"Message"}).fill("Please confirm the date from the latest notes.");
  await button("Send").click();
  await page.getByText(/In the workshop example, the notes don’t confirm a date yet/).waitFor();
  await link("Hob home").click();
  await page.getByText(/Fern checked the notebook and Pip pulled the findings together/).waitFor();
  await job.getByText("Job details", { exact: true }).click();
  await job.getByRole("link", { name: "Read report: Workshop brief", exact: true }).waitFor();
  assert.match(await job.getByRole("link", { name: "Read report: Workshop brief", exact: true }).getAttribute("href"), /^\/artifacts\/[^?]+\?version=1$/);
  await job.getByText(/Confirm the date first, then use the latest notes/).waitFor();
  await job.getByText(longResultTail, { exact: true }).waitFor();
  assert.equal(fullResultReads, 2, "each opening of Job details reads the full result once");
  // Opening Job details while the thread follows keeps its start on screen.
  await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))));
  const summary = await job.getByText("Job details", { exact: true }).boundingBox(), thread = await page.locator(".thread").boundingBox();
  assert.ok(summary.y >= thread.y && summary.y + summary.height <= thread.y + thread.height, `Job details scrolled out of view: summary ${summary.y}, thread ${thread.y}-${thread.y + thread.height}`);
  assert.equal(await job.getByText("This is only the activity summary.", { exact: true }).count(), 0);
  await page.getByRole("link",{name:/workshop-brief\.md/}).waitFor();
  // A link to one of the job's steps opens its closed Job details and shows the step.
  const stepID = await job.locator(".hb-live-job-steps > li").first().getAttribute("data-work-id");
  await page.goto(`${origin}/?work=${encodeURIComponent(stepID)}`);
  await expect.poll(() => job.locator("details.hb-live-job-details").evaluate(details => details.open)).toBe(true);
  await expect(job.locator(`[data-work-id="${stepID}"]`)).toBeInViewport();
  // Bracken's messages land after a ?work= link has opened Job details, so the card stops being the day's first entry; it must stay the same, open element.
  const brackenMessages = url => url.pathname === "/v1/chat-turns" && url.searchParams.get("bot") === "bracken" || /^\/v1\/sessions\/bot(?:%3A|:)bracken$/i.test(url.pathname);
  let releaseMessages;
  const messagesHeld = new Promise(resolve => { releaseMessages = resolve; });
  await page.route(brackenMessages, async route => { await messagesHeld; await route.fallback(); });
  await page.goto(`${origin}/?work=${encodeURIComponent(stepID)}`);
  const openedDetails = job.locator("details.hb-live-job-details");
  await expect.poll(() => openedDetails.evaluate(details => details.open)).toBe(true);
  await openedDetails.evaluate(details => { details.dataset.opened = "true"; });
  releaseMessages();
  await page.locator(".msg.me .txt").filter({ hasText: /Ask Fern to check the workshop notebook/ }).first().waitFor();
  await expect(job.locator('details.hb-live-job-details[data-opened="true"][open]')).toHaveCount(1);
  await expect(job.locator(`[data-work-id="${stepID}"]`)).toBeInViewport();
  await page.unroute(brackenMessages);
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
  await job.getByRole("status").getByText("Ready to read", { exact: true }).waitFor();
  assert.equal(await job.getAttribute("data-job-id"), jobID);
  assert.equal(await job.count(), 1);
  const ownExample = page.locator(".msg.me .txt").filter({ hasText: /Ask Fern to check the workshop notebook/ });
  assert.equal(await ownExample.count(), 1);
  assert.doesNotMatch(await ownExample.innerText(), /memory:recall|Earlier reminder for the model/);
  await page.unroute(brackenHistory);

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
  await page.goto(origin+"/jobs/pricing-scan");
  await link("Read delivery →").click();
  const delivery = page.getByRole("region", { name: "Delivery" });
  await delivery.getByRole("heading", { name: "Findings" }).waitFor();
  await delivery.getByRole("link", { name: "Report details" }).click();
  await page.getByRole("heading", { name: "Findings" }).waitFor();
  // Beside the report first, then widened to the full chat.
  await button("Ask Fern").click();
  const reportChat = page.getByRole("complementary", { name: "Chat", exact: true });
  await reportChat.getByText("Asking about", { exact: true }).waitFor();
  await expect(reportChat.getByRole("textbox", { name: "Message" })).toBeFocused();
  await reportChat.getByRole("button", { name: "Widen chat", exact: true }).click();
  await page.getByRole("button", { name: "Put chat back beside the page", exact: true }).waitFor();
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
  await page.waitForURL(url => url.pathname === "/inbox");
  await link("Files").click();
  await page.getByRole("heading", { name: "Files", exact: true, level: 1 }).waitFor();
  // Opening in a new tab reads a file too, and focus stays in the list as it leaves Unread.
  {
    const filesContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block" });
    const filesPage = await filesContext.newPage();
    filesPage.on("pageerror", e => errors.push(e.message));
    const notes = ["First", "Second", "Third"].map((name, i) => ({ id: `note-${i}`, kind: "update", title: `${name} note`, text: "", bot: "pip", team: "hollow", date: new Date(Date.now() - i * 1000).toISOString(), read: false, archived: false }));
    await filesContext.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), artifacts: [], deliveries: notes } });
    });
    await filesContext.route("**/v1/hearth/deliveries/*", route => {
      notes.find(note => route.request().url().endsWith(note.id)).read = true;
      return route.fulfill({ json: {} });
    });
    await filesPage.goto(origin + "/artifacts?show=unread");
    const card = name => filesPage.getByRole("main").getByRole("link", { name: new RegExp(`${name} note`) });
    const newTab = async open => {
      const tab = filesContext.waitForEvent("page");
      await open();
      await (await tab).close();
    };
    await newTab(() => card("First").click({ button: "middle" }));
    await expect(card("First")).toHaveCount(0);
    await card("Second").focus();
    await newTab(() => filesPage.keyboard.press("ControlOrMeta+Enter"));
    await expect(card("Second")).toHaveCount(0);
    await expect(card("Third"), "focus was lost with the file that was read").toBeFocused();
    await newTab(() => filesPage.keyboard.press("ControlOrMeta+Enter"));
    await filesPage.getByRole("status").getByText("Nothing unread.", { exact: true }).waitFor();
    await expect(filesPage.locator("#hearth-main"), "focus was lost with the last unread file").toBeFocused();
    await filesContext.close();
  }
  // Archiving hides the report from All and Unread, but keeps it.
  const shelved = page.getByRole("main").getByRole("link", { name: /What people keep asking us/ });
  const show = page.getByRole("group", { name: "Show", exact: true });
  await expect(shelved).toHaveCount(0);
  await show.getByRole("button", { name: /^Unread/ }).click();
  await page.waitForURL(url => url.searchParams.get("show") === "unread");
  await expect(shelved).toHaveCount(0);
  await show.getByRole("button", { name: "Archived", exact: true }).click();
  await page.getByLabel("Search files").fill("What people keep");
  await shelved.click();
  const path = new URL(page.url()).pathname;
  await assertNoBreadcrumb("A report");
  await expect(page.getByRole("banner").getByRole("link", { name: "Files", exact: true })).toHaveAttribute("aria-current", "page");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("What people keep asking us");
  // Opening reads a report; Mark unread holds until the next visit.
  const readFlags = () => page.evaluate(() => fetch("/v1/hearth").then(r => r.json()).then(s => s.deliveries.filter(d => d.artifact === "support-report").map(d => d.read)));
  const fromMore = async name => { await button("More actions").click(); await button(name).click(); };
  await expect.poll(readFlags).not.toContain(false);
  await fromMore("Mark unread");
  await page.getByRole("status").filter({ hasText: "Marked unread." }).waitFor();
  await page.waitForTimeout(2600);
  assert.ok((await readFlags()).every(read => !read), "the report was marked read again while still open");
  await page.reload();
  await expect.poll(readFlags).not.toContain(false);
  await fromMore("Restore");
  await page.getByRole("status").filter({ hasText: "Restored to Files." }).waitFor();
  await page.getByLabel("What would you like changed or reviewed?").fill("Add a named next step");
  await button("Ask for changes").click();
  await page.getByRole("option", { name: "Version 2" }).waitFor({state:"attached"});
  await button("Compare").click();
  await page.getByRole("heading", { name: "Version 1" }).waitFor();
  await page.getByText("You asked:").waitFor();
  await button("Keep version 2").click();
  await page.getByRole("status").filter({ hasText: "Version 2 kept." }).waitFor();
  await button("Close comparison").click();
  await page.getByRole("option", { name: "Version 2, kept" }).waitFor({state:"attached"});
  await button("Share").click();
  await page.getByLabel("Their Hob account (try reviewer)").fill("reviewer");
  await button("Give access").click();
  await page.getByLabel("Link for people with access").waitFor();
  const restricted = await page.getByLabel("Link for people with access").inputValue();
  await openSettings();
  await switchAccount("Use sample reviewer");
  await page.goto(restricted);
  await page.getByRole("heading", { name: "What people keep asking us" }).waitFor();
  assert.match(await page.locator("main").innerText(), /Shared report · version 2/i);
  await openSettings();
  await switchAccount("Use sample owner");
  await page.goto(origin+path);
  await button("Share").click();
  // Slow and refused answers, and a report that changes while it is open.
  {
    const reportContext = await browser.newContext({ viewport: { width: 390, height: 844 }, serviceWorkers: "block" });
    const reportPage = await reportContext.newPage();
    reportPage.on("pageerror", e => errors.push(e.message));
    const text = Array.from({ length: 30 }, (_, i) => `Paragraph ${i + 1} of the brief.`).join("\n\n"), date = new Date().toISOString();
    const version = number => ({ number, base: number - 1, text, date, job: "", files: ["pdf", "csv"].map(format => ({ name: `quarterly-customer-support-report.${format}`, format, size: 2048 })) });
    const entry = number => ({ id: `brief-${number}`, kind: "result", title: "Long brief", text: "", artifact: "brief", version: number, bot: "pip", team: "hollow", date, read: false, archived: false });
    const brief = { id: "brief", title: "Long brief", bot: "pip", team: "hollow", approved: 0, versions: [version(1)] };
    const entries = [entry(1)], reads = [];
    let name = "Pip", refuse = false, offline = false, refused = 0, reading = Promise.resolve();
    await reportContext.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), artifacts: [brief], deliveries: entries } });
    });
    await reportContext.route(url => url.pathname === "/v1/bots", async route => {
      const response = await route.fetch(), body = await response.json();
      const rename = bots => bots.map(bot => bot.id === "pip" ? { ...bot, display_name: name } : bot);
      await route.fulfill({ response, json: Array.isArray(body) ? rename(body) : { ...body, bots: rename(body.bots) } });
    });
    await reportContext.route("**/v1/hearth/deliveries/*", async route => {
      const id = route.request().url().split("/").at(-1);
      reads.push(id);
      await reading;
      if (offline) {
        refused++;
        return route.fulfill({ status: 503, json: { error: "Hob is restarting." } });
      }
      const { read, versions = [] } = route.request().postDataJSON();
      for (const item of entries) if ([id, ...versions].includes(item.id)) item.read = read;
      await route.fulfill({ json: {} });
    });
    await reportContext.route("**/v1/hearth/artifacts/brief", async route => {
      if (refuse) return route.fulfill({ status: 409, json: { error: "This report changed." } });
      brief.approved = route.request().postDataJSON().version;
      await route.fulfill({ json: {} });
    });
    const press = label => reportPage.getByRole("button", { name: label, exact: true });
    const picker = reportPage.getByLabel("Version", { exact: true });
    const titleTop = () => reportPage.getByRole("heading", { name: "Long brief", level: 1, exact: true }).evaluate(el => Math.round(el.getBoundingClientRect().top));
    // Marking read changes the open menu without dropping focus.
    let read;
    reading = new Promise(resolve => { read = resolve; });
    await reportPage.goto(origin + "/artifacts/brief");
    await press("More actions").click();
    await press("Mark read").focus();
    read();
    await expect(press("Mark unread"), "the menu lost focus when the report was read").toBeFocused();
    await reportPage.keyboard.press("Escape");
    // Long file names stay on screen.
    await press("Download").click();
    for (const width of [390, 320]) {
      await reportPage.setViewportSize({ width, height: 844 });
      const list = await reportPage.locator(".hb-menu-list").boundingBox();
      assert.ok(list.x >= 0 && list.x + list.width <= width, `the download list runs off the side at ${width}px`);
    }
    await reportPage.keyboard.press("Escape");
    // Neither answer to Keep it moves the page.
    await reportPage.setViewportSize({ width: 390, height: 844 });
    await reportPage.getByText("Paragraph 25 of the brief.", { exact: true }).scrollIntoViewIfNeeded();
    const place = await titleTop();
    assert.ok(place < -200, "the report did not scroll");
    refuse = true;
    await press("Keep it").press("Enter");
    await reportPage.getByText("This report changed.").waitFor();
    await expect(press("Keep it"), "a refused answer dropped focus").toBeFocused();
    refuse = false;
    await press("Keep it").click();
    await press("Keep it").waitFor({ state: "detached" });
    await expect(picker).toBeFocused();
    assert.ok(Math.abs(await titleTop() - place) <= 2, "keeping a report scrolled it");
    // A version that arrives while the report is open is read once, and only when shown.
    brief.versions.push(version(2));
    entries.push(entry(2));
    await expect(picker).toHaveValue("2");
    await expect.poll(() => entries[1].read, "the new version stayed unread").toBe(true);
    await press("More actions").click();
    await press("Mark unread").click();
    const unread = () => entries.filter(item => !item.read).map(item => item.version);
    await expect.poll(unread).toEqual([1, 2]);
    const show = async number => {
      await picker.selectOption(String(number));
      await expect(press("Compare")).toHaveCount(number > 1 ? 1 : 0);
    };
    const arrive = async number => {
      await show(1);
      const sent = reads.length;
      brief.versions.push(version(number));
      entries.push(entry(number));
      await expect(picker.getByRole("option")).toHaveCount(number);
      assert.equal(reads.length, sent, "a version nobody has looked at was marked read");
    };
    // A refused Mark read still lets the version be read when it is opened.
    await arrive(3);
    offline = true;
    await press("More actions").click();
    await press("Mark read").click();
    await expect.poll(() => refused).toBe(1);
    offline = false;
    await show(3);
    await expect.poll(unread, "a refused Mark read stopped the version being read, or undid one marked unread").toEqual([1, 2]);
    // So does a refused read on opening it.
    await arrive(4);
    offline = true;
    await show(4);
    await expect.poll(() => refused).toBe(2);
    offline = false;
    await show(1);
    await show(4);
    await expect.poll(unread, "a refused read was never tried again").toEqual([1, 2]);
    // Mark unread holds, whichever version is shown next.
    await press("More actions").click();
    await press("Mark read").click();
    await expect.poll(unread).toEqual([]);
    await press("More actions").click();
    await press("Mark unread").click();
    await expect.poll(unread).toEqual([1, 2, 3, 4]);
    const sent = reads.length;
    for (const number of [1, 4, 3]) await show(number);
    assert.equal(reads.length, sent, "a version marked unread was marked read again");
    await show(1);
    // Choosing another version closes a comparison for good.
    await picker.selectOption("2");
    await press("Compare").click();
    await expect(press("Close comparison")).toBeFocused();
    await reportPage.goBack();
    await expect(picker).toHaveValue("1");
    await picker.selectOption("2");
    await expect(press("Compare")).toBeVisible();
    await expect(picker, "the comparison opened again by itself").toBeFocused();
    // A long name gives way to the other actions, and an empty bar takes no room.
    name = "Bartholomew the Researcher";
    await reportPage.setViewportSize({ width: 320, height: 844 });
    await reportPage.reload();
    await reportPage.getByRole("link", { name: "Ask Bartholomew the Researcher", exact: true }).waitFor();
    for (const label of ["Compare", "Keep it"]) {
      assert.ok(await press(label).evaluate(el => el.scrollWidth <= el.clientWidth), `${label} is cut short beside a long name`);
    }
    assert.ok(await reportPage.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "the bar runs off the side");
    Object.assign(brief, { bot: "someone-gone", approved: 1, versions: [version(1)] });
    await reportPage.reload();
    await expect(reportPage.getByRole("option", { name: "Version 1, kept" })).toBeAttached();
    await expect(reportPage.locator(".hb-readpage-bar")).toBeHidden();
    await reportContext.close();
  }
  // A slow answer leaves focus with someone typing.
  {
    const account = page.getByLabel(/^Their Hob account/);
    let release;
    const held = new Promise(resolve => { release = resolve; });
    const changes = url => url.pathname === `/v1/hearth${path}`;
    await page.route(changes, async route => { await held; await route.continue(); });
    await button("Stop sharing").click();
    await account.fill("reviewer");
    release();
    await button("Stop sharing").waitFor({ state: "hidden" });
    await expect(account, "a slow answer pulled focus from the account field").toBeFocused();
    await page.unroute(changes);
    await button("Give access").click();
    await button("Stop sharing").waitFor();
  }
  const revocation = page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === `/v1/hearth${path}` && r.request().postDataJSON()?.action === "revoke");
  await button("Stop sharing").click();
  assert.ok((await revocation).ok(), "revoking the share failed");
  await button("Stop sharing").waitFor({ state: "hidden" });
  await expect(page.getByRole("heading", { name: /^Share version/ }), "focus was lost with the button").toBeFocused();
  await openSettings();
  await switchAccount("Use sample reviewer");
  const denied = page.waitForResponse(r => r.request().method() === "GET" && new URL(r.url()).pathname.startsWith("/v1/hearth/shared/"));
  await page.goto(restricted);
  assert.equal((await denied).status(), 404, "the revoked reviewer can still open the saved URL");
  await page.getByRole("main").getByText("This version is unavailable to your account.", { exact: true }).waitFor();
  assert.equal(await page.getByRole("heading", { name: "What people keep asking us" }).count(), 0);
  await openSettings();
  await switchAccount("Use sample owner");
  await page.goto(origin+"/schedules");
  await link("Add a monitor").waitFor();
  await assertNoBreadcrumb("Schedules");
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
  assert.equal(await page.getByRole("navigation", { name: "Breadcrumb", exact: true }).getByRole("link", { name: "Schedules", exact: true }).getAttribute("href"), "/schedules");
  await page.getByText("Sample jobs",{exact:true}).click();
  await button("Use sample brief").click();
  await page.getByRole("radio", { name: "Every 30 seconds · test" }).check();
  await button("Create schedule").click();
  await button("Run now").click();
  await link("Last job").click();
  await link("Read delivery →").waitFor();

  // The schedule builder, from a browser in Chicago: its zone, Once and Custom cadences, and the live Summary.
  {
    const scheduler = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "America/Chicago" });
    scheduler.on("pageerror", e => errors.push(e.message));
    // The owner saved a zone in Settings above; the sample reviewer has none, so the builder offers the browser's.
    await scheduler.context().addCookies([{ name: "hob_sample_account", value: "reviewer", url: origin }]);
    const chicagoDay = days => new Intl.DateTimeFormat("en-CA", { timeZone: "America/Chicago", year: "numeric", month: "2-digit", day: "2-digit" }).format(Date.now() + days * 86_400_000);
    const openBuilder = async () => {
      await scheduler.goto(origin + "/schedules/new");
      await scheduler.getByRole("heading", { name: "What should be ready when you return?", exact: true }).waitFor();
    };
    const summary = scheduler.getByRole("complementary", { name: "Summary", exact: true });
    const sentence = summary.locator(".hb-sb-sentence");
    const runs = summary.getByRole("listitem");
    const previewRun = scheduler.getByRole("button", { name: "Preview first run", exact: true }), create = scheduler.getByRole("button", { name: "Create schedule", exact: true });
    // The zone is always a real one: the browser's by default, and the picker offers no empty choice.
    await openBuilder();
    await scheduler.locator(".hb-sb-zone").getByText("America/Chicago", { exact: true }).waitFor();
    await scheduler.getByRole("button", { name: "Change time zone", exact: true }).click();
    const zone = scheduler.getByLabel("Time zone", { exact: true });
    assert.equal(await zone.inputValue(), "America/Chicago");
    assert.equal(await zone.locator('option[value=""]').count(), 0, "the zone picker offers no zone");
    for (const cadence of ["Daily", "Once", "Custom"]) {
      await scheduler.getByRole("radio", { name: cadence, exact: true }).check();
      if (cadence === "Custom") await scheduler.getByRole("button", { name: "Wednesday", exact: true }).click();
      await assertHobAccessibility(scheduler);
    }
    // A schedule in another zone than the workspace's says so in the list.
    await scheduler.getByRole("radio", { name: "Daily", exact: true }).check();
    await scheduler.getByLabel("The job", { exact: true }).fill("Send the morning digest for Tokyo.");
    await zone.selectOption("Asia/Tokyo");
    await expect(sentence).toContainText("Asia/Tokyo time");
    await create.click();
    await scheduler.waitForURL(origin + "/schedules");
    await scheduler.locator(".hb-table-row").filter({ hasText: "Send the morning digest for Tokyo." }).getByText("Every day · 06:30 · Asia/Tokyo", { exact: true }).waitFor();
    // Custom days: the Summary waits for a day, then lists the next four runs on the chosen days.
    await openBuilder();
    await scheduler.getByLabel("The job", { exact: true }).fill("Summarise the support queue for the team.");
    await scheduler.getByText("Job title (optional)", { exact: true }).click();
    await scheduler.getByLabel("Title", { exact: true }).fill("Custom day digest");
    await scheduler.getByRole("radio", { name: /^Fern/ }).check();
    await scheduler.getByRole("radio", { name: "Custom", exact: true }).check();
    await summary.getByText("Choose at least one day.", { exact: true }).waitFor();
    for (const action of [previewRun, create]) {
      assert.ok(await action.isDisabled(), "a custom schedule with no days could be previewed or created");
      await expect(action).toHaveAccessibleDescription("Choose at least one day.");
    }
    for (const day of ["Monday", "Thursday"]) await scheduler.getByRole("button", { name: day, exact: true }).click();
    assert.deepEqual(await Promise.all(["Monday", "Tuesday", "Thursday"].map(day => scheduler.getByRole("button", { name: day, exact: true }).getAttribute("aria-pressed"))), ["true", "false", "true"]);
    await scheduler.getByLabel("Time", { exact: true }).fill("07:15");
    await expect(sentence).toContainText("on Mondays and Thursdays at 07:15 America/Chicago time");
    await expect(runs).toHaveCount(4);
    for (const run of await runs.allInnerTexts()) assert.match(run, /^(Mon|Thu) /);
    await previewRun.click();
    await summary.getByRole("status").filter({ hasText: /^First run: (Mon|Thu) .* at 07:15, America\/Chicago time\.$/ }).waitFor();
    await create.click();
    await scheduler.waitForURL(origin + "/schedules");
    await scheduler.locator(".hb-table-row").filter({ hasText: "Custom day digest" }).getByText("Mon, Thu · 07:15", { exact: true }).waitFor();
    // Once: the date starts tomorrow in the schedule's zone, and the Summary shows the single run.
    await openBuilder();
    await scheduler.getByLabel("The job", { exact: true }).fill("Check the orchard notebook once.");
    await scheduler.getByRole("radio", { name: "Once", exact: true }).check();
    const onceDate = scheduler.getByLabel("Date", { exact: true });
    assert.equal(await onceDate.inputValue(), chicagoDay(1));
    assert.equal(await onceDate.getAttribute("max"), chicagoDay(365));
    const once = chicagoDay(40), [year, month, day] = once.split("-").map(Number), onceDay = new Date(Date.UTC(year, month - 1, day, 12));
    const named = options => onceDay.toLocaleDateString("en-GB", { timeZone: "UTC", ...options });
    await onceDate.fill(once);
    await scheduler.getByLabel("Time", { exact: true }).fill("09:00");
    await expect(sentence).toContainText(`once, on ${named({ weekday: "long" })} ${day} ${named({ month: "long" })} ${year}, at 09:00 America/Chicago time`);
    const onceLabel = named({ weekday: "short", day: "numeric", month: "short" });
    await expect(runs).toHaveText([onceLabel]);
    await create.click();
    await scheduler.waitForURL(origin + "/schedules");
    await scheduler.locator(".hb-table-row").filter({ hasText: "Check the orchard notebook once." }).getByText(`Once · ${onceLabel} · 09:00`, { exact: true }).waitFor();
    await scheduler.close();
  }

  await page.setViewportSize({width:390,height:844});
  const tabBar = page.locator(".hb-tabbar");
  await page.goto(origin + "/settings/delivery");
  await page.getByRole("heading", { name: "Settings", exact: true }).waitFor();
  for (const height of [844, 667, 760]) {
    await page.setViewportSize({ width: 390, height });
    assert.ok(await page.locator(".hb-settings-form").evaluate(el => el.scrollWidth <= el.clientWidth), "Settings controls overflowed on mobile");
    const root = page.locator("#root");
    await root.evaluate(el => { el.scrollTop = 0; });
    const pinned = async () => {
      const box = await tabBar.boundingBox();
      assert.ok(Math.abs(box.y + box.height - height) <= 1, "tab bar left the viewport bottom");
    };
    await pinned();
    await root.evaluate(el => { el.scrollTop = el.scrollHeight; });
    assert.ok(await root.evaluate(el => el.scrollTop > 0), "Settings did not scroll");
    await pinned();
    await button("Save preferences").scrollIntoViewIfNeeded();
    const save = await button("Save preferences").boundingBox();
    const bar = await tabBar.boundingBox();
    // Scrolling can leave a sub-pixel offset at the top edge.
    assert.ok(save.y > -1, "Save preferences is above the viewport");
    assert.ok(save.y + save.height <= bar.y, "Save preferences is covered by the tab bar");
    assert.ok(await button("Save preferences").evaluate(el => {
      const box = el.getBoundingClientRect();
      return el.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2));
    }), "Save preferences cannot be tapped");
  }
  await page.setViewportSize({width:390,height:844});
  await page.goto(origin);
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
  // The header is the same on every page, apart from the open room's own buttons.
  const phoneHeader = () => page.locator(".hb-top").evaluate(header => [...header.querySelectorAll(".hb-workshop, .hb-chips a")].map(el => el.textContent.trim()));
  const phoneHomeHeader = await phoneHeader();
  await page.goto(origin + "/inbox");
  await page.getByRole("heading", { name: "Inbox", exact: true }).waitFor();
  await assertPhoneWorkspaceHeader();
  assert.deepEqual(await phoneHeader(), phoneHomeHeader);
  // Phones have no channel list heartbeat, so a pause is said above the page instead.
  await page.goto(origin + "/schedules");
  await button("Pause automatic source checks").click();
  await button("Resume automatic source checks").waitFor();
  assert.equal(await page.locator(".hb-paused-note").count(), 0, "Schedules repeated its own pause notice");
  // The router treats these as Schedules too, so they mustn't repeat the notice either.
  for (const path of ["/schedules/", "/Schedules"]) {
    await page.goto(origin + path);
    await button("Resume automatic source checks").waitFor();
    assert.equal(await page.locator(".hb-paused-note").count(), 0, `${path} repeated the Schedules pause notice`);
  }
  await page.goto(origin + "/schedules/new");
  await page.locator(".hb-paused-note").waitFor({ state: "visible" });
  await page.goto(origin);
  await page.locator(".hb-paused-note").filter({ hasText: "Automatic source checks paused." }).waitFor({ state: "visible" });
  await page.goto(origin + "/schedules");
  await button("Resume automatic source checks").click();
  await button("Pause automatic source checks").waitFor();
  await page.goto(origin);
  await page.getByRole("textbox", { name: "Message" }).waitFor();
  // The channel list leaves a tablet's chat column narrow, so its actions go under the name; phones move them into the top row.
  for (const width of [760]) {
    await page.setViewportSize({ width, height: 844 });
    const measure = () => page.locator(".hb-room .room-head").evaluate(header => {
      const range = document.createRange();
      range.selectNodeContents(header.querySelector(".meta"));
      const identity = header.querySelector(".grow").getBoundingClientRect();
      const name = header.querySelector("h1");
      // An ellipsis adds a second rect on the same line, so count lines by their tops.
      return { subtitleLines: new Set([...range.getClientRects()].map(rect => Math.round(rect.top))).size,
        actionsTop: header.querySelector(".room-actions").getBoundingClientRect().top, identityBottom: identity.bottom,
        nameShown: identity.width > 0 && name.scrollWidth <= name.clientWidth };
    });
    // The header lays out again after the resize, so wait for it to settle before measuring.
    await expect.poll(async () => (await measure()).nameShown, { message: `chat name hidden or cut off at ${width}px` }).toBe(true);
    const phoneHeader = await measure();
    assert.equal(phoneHeader.subtitleLines, 1, `chat subtitle wrapped at ${width}px`);
    assert.ok(phoneHeader.actionsTop >= phoneHeader.identityBottom, `chat actions squeezed beside the identity at ${width}px`);
  }
  await page.setViewportSize({ width: 390, height: 844 });
  await message.fill("What time is it right now?");
  await assertReplyToastClear(page, () => button("Send").click());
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
  await job.getByRole("status").getByText("Ready to read", { exact: true }).waitFor();
  const jobBox = await job.boundingBox();
  assert.ok(jobBox && jobBox.x >= 0 && jobBox.x + jobBox.width <= 390, "live job card overflowed the phone viewport");
  await assertHobAccessibility(page);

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

  // The example chip goes once the example has been sent, so run it again from the workshop's own text.
  assert.equal(await button("Try an example").count(), 0, "the example was offered again after it ran");
  await message.fill(await page.evaluate(() => fetch("/v1/hearth").then(response => response.json()).then(snapshot => snapshot.chatExample)));
  await button("Send").click();
  await page.getByRole("article", { name: "Live job", exact: true }).nth(1).getByRole("status").getByText("Ready to read", { exact: true }).waitFor();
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
  // Archiving any version archives the group, so an older one doesn't reappear in its place.
  // A failed update leaves the whole group as it was, with Archive still offered.
  await page.route("**/v1/hearth/deliveries/**", route => route.fulfill({ status: 503, json: { error: "Inbox is busy" } }));
  await button("Archive").click();
  await page.getByText("Inbox is busy").first().waitFor();
  await page.unroute("**/v1/hearth/deliveries/**");
  assert.equal(await button("Archive").isEnabled(), true, "a failed archive took away the Archive retry");
  // One request archives the group; the controls wait for it.
  const groupWrites = [];
  await page.route("**/v1/hearth/deliveries/**", async route => { groupWrites.push(route.request().postDataJSON()); await new Promise(resolve => setTimeout(resolve, 400)); await route.continue(); });
  await button("Archive").click();
  assert.equal(await button("Archive").isDisabled(), true, "Archive stayed enabled while the group was updating");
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
  await page.goto(origin);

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

  // Exercise the NewBot component against controlled tool discovery and
  // creation results. Its suggested first task must remain an unsent draft.
  const catalog = await browser.newPage({ serviceWorkers: "block" });
  catalog.on("pageerror", e => errors.push(e.message));
  let created;
  let toolUnavailable = true;
  let availableTools = ["web_search"];
  let sentTurns = 0;
  await catalog.route("**/v1/tools", route => toolUnavailable
    ? route.fulfill({ status: 503, json: { error: "tools offline" } })
    : route.fulfill({ json: { tools: availableTools.map(name => ({ name })) } }));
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
  await catalog.route("**/v1/bots/code-reviewer", route => route.fulfill({ json: created }));
  await catalog.route("**/v1/chat-turns**", route => {
    if (route.request().method() === "POST") sentTurns++;
    return route.continue();
  });
  await catalog.goto(origin + "/bots/new");
  await catalog.getByRole("heading", { name: "Hob catalog", exact: true }).waitFor();
  const cards = catalog.locator(".hb-catalog-card");
  assert.equal(await cards.count(), 6);
  for (const [name, description, tools] of [
    ["Researcher", "Finds reliable sources and brings you clear answers.", ["Search the web", "Read a web page", "Check the time"]],
    ["Daily Brief", "Summarises what needs your attention and suggests a next step.", ["Check your Inbox", "Check the time"]],
    ["Report Writer", "Turns your notes into a clear report with practical next steps.", ["Read a file", "Send to your Inbox"]],
    ["Watchkeeper", "Watches a source and flags changes that matter to you.", ["Read a web page", "Set up a watch", "Check the time"]],
    ["Code Reviewer", "Checks pull requests for bugs, security risks and missing tests.", ["List GitHub repositories", "List pull requests", "Read a pull request", "Read pull request changes", "Read a GitHub file", "Read check runs", "Read commit status", "Read pull request commits", "Read pull request reviews", "Read pull request comments", "Compare GitHub refs", "Comment on GitHub", "Review on GitHub"]],
    ["Code Engineer", "Prepares bounded file changes on its own branch and opens a pull request.", ["List GitHub repositories", "List pull requests", "Read a pull request", "Read pull request changes", "Read a GitHub file", "Read check runs", "Read commit status", "Read pull request commits", "Read pull request reviews", "Read pull request comments", "Compare GitHub refs", "Create a GitHub branch", "Commit GitHub changes", "Open a pull request"]],
  ]) {
    const card = cards.filter({ has: catalog.getByRole("heading", { name, exact: true }) });
    assert.equal(await card.locator(":scope > p").textContent(), description);
    assert.deepEqual(await card.getByRole("listitem").allTextContents(), tools);
  }
  assert.doesNotMatch((await cards.allTextContents()).join(" "), /Investigate the user's question|Disclose missing sources|Preserve source links|State exactly what you observed|Read the repository's own rules first/);
  await catalog.getByRole("button", { name: "Choose Researcher" }).click();
  await catalog.getByRole("heading", { name: "Make Researcher yours" }).waitFor();
  assert.equal(await catalog.getByLabel("Display name").inputValue(), "Researcher");
  const researcherInstructions = await catalog.getByLabel("Instructions", { exact: true }).inputValue();
  assert.match(researcherInstructions, /^Investigate the user's question\./);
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
  await catalog.getByText("Available here: Search the web.", { exact: true }).waitFor();
  await catalog.getByRole("button", { name: "Create agent" }).click();
  await catalog.waitForURL(origin + "/bots/researcher");
  await catalog.getByRole("heading", { name: "Researcher", exact: true }).waitFor();
  const firstTask = await catalog.getByRole("textbox", { name: "Message", exact: true }).inputValue({ timeout: 8000 });
  assert.match(firstTask, /^Research a topic I give you\./);
  assert.deepEqual(created.tools, ["web_search"]);
  assert.equal(created.instructions, researcherInstructions);
  assert.equal(sentTurns, 0);
  // Hobs after the first three have a drawn portrait, which the phone's chip and the tablet's header keep beside the name.
  await catalog.setViewportSize({ width: 390, height: 844 });
  const chip = catalog.locator(".hb-chips a", { hasText: "Researcher" });
  await expect(chip.locator(".hb-portrait"), "the phone chip lost the drawn portrait").toHaveCount(1);
  const drawn = () => catalog.locator(".hb-room .room-head").evaluate(header => {
    const portrait = header.querySelector(":scope > svg.hb-portrait");
    return { shown: !!portrait && getComputedStyle(portrait).display !== "none" };
  });
  // Bare header icons stay hidden up to 860px, so the portrait must hold there too.
  await catalog.setViewportSize({ width: 760, height: 844 });
  assert.ok((await drawn()).shown, "the drawn portrait was hidden in the tablet chat header");
  await catalog.setViewportSize({ width: 1280, height: 720 });
  await catalog.goto(origin + "/bots/new");
  await catalog.getByRole("button", { name: "Choose Code Reviewer", exact: true }).click();
  await catalog.getByRole("heading", { name: "Make Code Reviewer yours", exact: true }).waitFor();
  await catalog.getByText("Connect a suggested tool before creating this starter.", { exact: true }).waitFor();
  assert.ok(await catalog.getByRole("button", { name: "Create agent", exact: true }).isDisabled());
  availableTools = ["github_repos", "github_pull_request", "github_pull_request_diff", "github_file"];
  await catalog.goto(origin + "/bots/new");
  await catalog.getByRole("button", { name: "Choose Code Reviewer", exact: true }).click();
  await catalog.getByText("Available here: List GitHub repositories, Read a pull request, Read pull request changes, Read a GitHub file.", { exact: true }).waitFor();
  await catalog.getByRole("button", { name: "Create agent", exact: true }).click();
  await catalog.waitForURL(origin + "/bots/code-reviewer");
  assert.deepEqual(created.tools, availableTools);
  assert.equal(created.description, "Review pull requests against the repo's rules");
  assert.match(created.instructions, /AGENTS\.md, CLAUDE\.md, CONTRIBUTING\.md/);
  assert.match(await catalog.getByRole("textbox", { name: "Message", exact: true }).inputValue(), /Ask me for a PR link/);
  assert.equal(sentTurns, 0);
  await catalog.route(url => url.pathname === "/v1/hearth", async route => {
    const response = await route.fetch();
    const snapshot = await response.json();
    await route.fulfill({ response, json: { ...snapshot, jobs: [] } });
  });
  await catalog.goto(origin + "/hobs");
  const quietTeam = catalog.getByRole("main");
  await quietTeam.getByRole("heading", { name: "Your team", level: 1, exact: true }).waitFor();
  // With no jobs nobody is working or waiting on you: the summary says so, and every card offers new work instead.
  await quietTeam.getByText("Bracken, Fern, Pip and Code Reviewer are free for new work.", { exact: true }).waitFor();
  const quietCards = quietTeam.getByRole("article");
  await expect(quietCards).toHaveCount(4);
  for (const card of await quietCards.all()) await expect(card.getByRole("button", { name: /^Give .+ a job$/ })).toBeVisible();
  for (const action of ["Approve once", "Deny", "Review"]) await expect(quietTeam.getByRole("button", { name: action, exact: true })).toHaveCount(0);
  await catalog.close();

  const githubPage = await browser.newPage({ serviceWorkers: "block" });
  githubPage.on("pageerror", e => errors.push(e.message));
  await githubPage.route(url => url.pathname === "/v1/hearth", async route => {
    const response = await route.fetch();
    const snapshot = await response.json();
    await route.fulfill({ response, json: { ...snapshot, demo: false } });
  });
  let githubStatus = { connected: false, pending: false };
  let githubReads = 0, githubConnects = 0, githubDisconnects = 0;
  let githubDisabled = false, githubOffline = false;
  await githubPage.route("**/v1/github", route => {
    const method = route.request().method();
    assert.equal(new URL(route.request().url()).search, "");
    if (githubDisabled) return route.fulfill({ status: 404, json: { error: "disabled" } });
    if (method === "POST") {
      githubConnects++;
      githubStatus = { ...githubStatus, pending: true, flow: "pending" };
      return route.fulfill({ json: { url: "https://github.com/login/device", code: "ABCD-EFGH" } });
    }
    if (method === "DELETE") {
      githubDisconnects++;
      githubStatus = { connected: false, pending: false };
      return route.fulfill({ status: 204 });
    }
    githubReads++;
    return githubOffline ? route.fulfill({ status: 503, json: { error: "offline" } }) : route.fulfill({ json: githubStatus });
  });
  await githubPage.goto(origin + "/settings/delivery");
  const pushSwitch = githubPage.getByRole("switch", { name: "Push notifications", exact: true });
  await pushSwitch.waitFor();
  assert.equal(await pushSwitch.isChecked(), false);
  // The browser's permission prompt and push service are stubbed; the node's push API is routed.
  const pushCalls = [];
  const { user_id: pushUser } = await (await githubPage.request.get(origin + "/v1/session")).json();
  await githubPage.route("**/v1/push", route => {
    const method = route.request().method();
    pushCalls.push(method);
    if (method === "GET") return route.fulfill({ json: { public_key: "AAAA" } });
    if (method === "POST") return route.fulfill({ json: { binding_id: "binding-1", expires_at: new Date(Date.now() + 86_400_000).toISOString(), user_id: pushUser } });
    return route.fulfill({ status: 204 });
  });
  await githubPage.evaluate(() => {
    const subscription = { endpoint: "https://push.example/hob", toJSON: () => ({ endpoint: "https://push.example/hob", keys: { p256dh: "key", auth: "auth" } }) };
    let current = null;
    const pushManager = { getSubscription: async () => current, subscribe: async () => (current = subscription) };
    Object.defineProperty(navigator, "serviceWorker", { configurable: true, value: { ready: Promise.resolve({ pushManager }) } });
    Notification.requestPermission = () => new Promise(resolve => { window.answerPermission = resolve; });
  });
  await pushSwitch.click();
  await githubPage.waitForFunction(() => typeof window.answerPermission === "function");
  assert.equal(await pushSwitch.isChecked(), true, "the switch did not move while permission was pending");
  await githubPage.evaluate(() => window.answerPermission("granted"));
  await githubPage.getByText("Attention requests and outcomes you asked for. This device only.", { exact: true }).waitFor();
  assert.equal(await pushSwitch.isChecked(), true, "the switch did not stay on after subscribing");
  assert.deepEqual(pushCalls, ["GET", "POST"]);
  await pushSwitch.click();
  await githubPage.waitForFunction(() => document.querySelector('[role=switch][aria-labelledby="push-label"]')?.getAttribute("aria-checked") === "false" && !document.querySelector('[role=switch][aria-labelledby="push-label"]').disabled);
  assert.deepEqual(pushCalls, ["GET", "POST", "DELETE"]);
  await githubPage.evaluate(() => { delete window.answerPermission; });
  await pushSwitch.click();
  await githubPage.waitForFunction(() => typeof window.answerPermission === "function");
  assert.equal(await pushSwitch.isChecked(), true);
  await githubPage.evaluate(() => window.answerPermission("denied"));
  await githubPage.getByText("Notifications are blocked. You can change this in your browser or device settings.", { exact: true }).waitFor();
  assert.equal(await pushSwitch.isChecked(), false, "a denied permission left the switch on");
  await githubPage.unroute("**/v1/push");
  await githubPage.getByRole("switch", { name: "Quiet hours", exact: true }).waitFor();

  const githubPanel = githubPage.getByRole("region", { name: "GitHub connection" });
  const connectGitHub = githubPanel.getByRole("button", { name: "Connect GitHub", exact: true });
  const disconnectGitHub = githubPanel.getByRole("button", { name: "Disconnect", exact: true });
  await githubPanel.getByText("Not connected", { exact: true }).waitFor();
  for (const flow of ["denied", "expired", "failed", "connected"]) {
    await connectGitHub.click();
    await githubPanel.getByText("ABCD-EFGH", { exact: true }).waitFor();
    assert.equal(await githubPanel.getByRole("link").getAttribute("href"), "https://github.com/login/device");
    assert.ok(await connectGitHub.isDisabled());
    githubStatus = flow === "connected" ? { connected: true, pending: false, login: "alice-gh", flow } : { connected: false, pending: false, flow };
    await githubPanel.getByText(flow === "connected" ? "Connected as alice-gh" : `GitHub authorisation ${flow === "denied" ? "was denied" : flow}. Connect again to retry.`, { exact: true }).waitFor();
    assert.equal(await githubPanel.getByText("ABCD-EFGH", { exact: true }).count(), 0);
  }
  const terminalReads = githubReads;
  await githubPage.waitForTimeout(2500);
  assert.equal(githubReads, terminalReads, "connected account kept polling");
  await githubPage.reload();
  await githubPanel.getByText("Connected as alice-gh", { exact: true }).waitFor();
  await disconnectGitHub.click();
  await githubPanel.getByText("Not connected", { exact: true }).waitFor();
  await connectGitHub.click();
  await githubPanel.getByText("ABCD-EFGH", { exact: true }).waitFor();
  await disconnectGitHub.click();
  await githubPanel.getByText("Not connected", { exact: true }).waitFor();
  assert.equal(githubConnects, 5);
  assert.equal(githubDisconnects, 2);
  githubOffline = true;
  await githubPage.reload();
  await githubPanel.getByRole("alert").waitFor();
  githubOffline = false;
  await githubPanel.getByRole("button", { name: "Retry status", exact: true }).click();
  await githubPanel.getByText("Not connected", { exact: true }).waitFor();
  githubDisabled = true;
  const disabledStatus = githubPage.waitForResponse(response => new URL(response.url()).pathname === "/v1/github" && response.status() === 404);
  await githubPage.reload();
  await disabledStatus;
  assert.equal(await githubPanel.count(), 0);
  await githubPage.close();
  assert.equal(demoGitHubRequests, 0, "sample workshop called the GitHub connector");

  // Drive the real chat UI against saved receipt records. Real scheduler
  // writes and ownership are exercised by the Go integration test.
  const receiptPage = await browser.newPage({ viewport: { width: 390, height: 844 }, serviceWorkers: "block", timezoneId: "UTC" });
  receiptPage.on("pageerror", e => errors.push(e.message));
  const transcriptEnd = new Date(Date.now() - 10_000).toISOString();
  const savedRequest = "Set a stretch reminder and a weekly review.";
  const savedReply = "The reminder and routine are saved.";
  const laterRequest = "Now show me the workshop files.";
  await receiptPage.route("**/v1/bots/bracken/sessions", route => route.fulfill({ json: {
    sessions: [{ id: "bot:bracken", updated_at: transcriptEnd }],
  } }));
  await receiptPage.route(/\/v1\/sessions\/bot(?:%3A|:)bracken\?chat=1$/i, route => route.fulfill({ json: {
    messages: [
      { seq: "1", role: "user", content: savedRequest, turn_id: "saved-turn" },
      { seq: "2", role: "assistant", content: savedReply, turn_id: "saved-turn" },
      { seq: "3", role: "user", content: laterRequest, turn_id: "later-turn" },
      { seq: "4", role: "assistant", content: "The files are ready to review.", turn_id: "later-turn" },
    ],
  } }));
  // The records look newer than the entire transcript. Only the durable
  // turn association can put them before the later exchange.
  const receipts = [
    { id: "reminder", kind: "once", status: "pending", turn_id: "saved-turn", title: "Time to stretch", created_at: new Date().toISOString(), due_at: new Date(Date.now() + 60_000).toISOString() },
    { id: "routine", kind: "recurring", status: "scheduled", turn_id: "saved-turn", title: "Weekly review", created_at: new Date().toISOString(), next_run: new Date(Date.now() + 300_000).toISOString(), schedule: "CRON_TZ=UTC */5 * * * *" },
  ];
  await receiptPage.route(url => url.pathname === "/v1/bots/bracken/schedule-receipts", async route => {
    if (route.request().method() === "DELETE" && new URL(route.request().url()).searchParams.get("id") === "reminder") {
      receipts[0].status = "cancelled";
      return route.fulfill({ status: 204 });
    }
    return route.fulfill({ json: { receipts } });
  });
  await receiptPage.route("**/v1/bots/bracken/routines", async route => {
    assert.deepEqual(route.request().postDataJSON(), { id: "routine", enabled: false });
    receipts[1].status = "paused";
    return route.fulfill({ status: 204 });
  });
  await receiptPage.goto(origin);
  const once = receiptPage.getByRole("article", { name: "One-time reminder receipt", exact: true });
  const routine = receiptPage.getByRole("article", { name: "Recurring routine receipt", exact: true });
  async function assertReceiptOrder() {
    const timeline = receiptPage.getByText(savedRequest, { exact: true })
      .or(receiptPage.getByText(savedReply, { exact: true }))
      .or(once).or(routine).or(receiptPage.getByText(laterRequest, { exact: true }));
    await timeline.last().waitFor();
    await receiptPage.getByText(laterRequest, { exact: true }).waitFor();
    const order = await timeline.evaluateAll(els => els.map(el => el.getAttribute("aria-label") || el.textContent.trim()));
    assert.equal(order.length, 5);
    assert.deepEqual(order.slice(0, 2), [savedRequest, savedReply]);
    assert.deepEqual(new Set(order.slice(2, 4)), new Set(["One-time reminder receipt", "Recurring routine receipt"]));
    assert.equal(order[4], laterRequest);
  }
  await once.getByText("Once", { exact: true }).waitFor();
  assert.equal(await once.locator("time").getAttribute("datetime"), receipts[0].due_at);
  await routine.getByText("Every 5 minutes (UTC)", { exact: true }).waitFor();
  assert.equal(await routine.locator("time").getAttribute("datetime"), receipts[1].next_run);
  await assertReceiptOrder();
  await once.getByRole("button", { name: "Cancel: Time to stretch" }).click();
  await routine.getByRole("button", { name: "Pause: Weekly review" }).click();
  await receiptPage.reload();
  await once.getByText("Cancelled", { exact: true }).waitFor();
  await routine.getByText("Paused", { exact: true }).waitFor();
  await assertReceiptOrder();
  assert.equal(await routine.locator("time").count(), 0);
  assert.ok(await routine.evaluate(el => el.getBoundingClientRect().right <= innerWidth));
  await receiptPage.close();
  const midnight = await browser.newPage({ serviceWorkers: "block", timezoneId: "UTC" });
  midnight.on("pageerror", e => errors.push(e.message));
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
  unconnected.on("pageerror", e => errors.push(e.message));
  await unconnected.goto(origin);
  const connect = unconnected.getByRole("complementary", { name: "Today", exact: true }).getByRole("region", { name: "Calendar", exact: true }).getByRole("link", { name: "How to connect (opens in a new tab)", exact: true });
  assert.match(await connect.getAttribute("href"), /docs\/user\/features\/google-calendar\.md$/);
  assert.equal(await unconnected.getByText("Calendar couldn’t be refreshed.", { exact: true }).count(), 0);
  await unconnected.close();

  // Appearance: System follows the device until the reader picks Light or Dark, which this browser keeps for every tab.
  const themed = await browser.newContext({ viewport: { width: 1440, height: 950 }, colorScheme: "light", serviceWorkers: "block", timezoneId: "UTC" });
  const watchPage = async () => {
    const opened = await themed.newPage();
    opened.on("pageerror", e => errors.push(e.message));
    opened.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${opened.url()}: ${message.text()}`);
    });
    return opened;
  };
  const settingsTab = await watchPage(), chatTab = await watchPage();
  await settingsTab.goto(origin + "/settings/delivery");
  await settingsTab.getByRole("heading", { name: "Settings", exact: true }).waitFor();
  await chatTab.goto(origin);
  await chatTab.getByRole("heading", { name: "Bracken", exact: true }).waitFor();
  const appearance = settingsTab.getByRole("group", { name: "Appearance", exact: true });
  await expect(appearance).toHaveAccessibleDescription("System follows this device. Saved in this browser.");
  const themeChoice = name => appearance.getByRole("radio", { name, exact: true });
  assert.ok(await themeChoice("System").isChecked());
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "light");
  const wordmark = chatTab.getByRole("link", { name: "Hob home", exact: true });
  assert.ok(await wordmark.locator("img").isVisible(), "light theme lost the drawn wordmark");
  // On System, a device switch applies at once.
  await settingsTab.emulateMedia({ colorScheme: "dark" });
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "dark");
  assert.equal(await settingsTab.locator(".hb").evaluate(el => getComputedStyle(el).colorScheme), "dark");
  await settingsTab.emulateMedia({ colorScheme: "light" });
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "light");
  // A choice applies without a reload, is saved and reaches the other tab, which reports itself hidden so only the storage event can bring it.
  await settingsTab.evaluate(() => { window.themeUnreloaded = true; });
  await chatTab.evaluate(() => Object.defineProperty(document, "hidden", { configurable: true, get: () => true }));
  await themeChoice("Dark").check();
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "dark");
  assert.equal(await settingsTab.evaluate(() => window.themeUnreloaded), true, "choosing Dark reloaded the page");
  assert.equal(await settingsTab.evaluate(() => localStorage.getItem("hob-theme")), "dark");
  await expect(chatTab.locator(".hb")).toHaveAttribute("data-theme", "dark", { timeout: 2000 });
  await chatTab.evaluate(() => delete document.hidden);
  // Dark shows the drawn wordmark lightened, behind the same single home link.
  await expect(wordmark.locator("img")).toBeVisible();
  assert.match(await wordmark.locator("img").evaluate(img => getComputedStyle(img).filter), /invert/, "dark theme kept the dark wordmark ink");
  assert.equal(await chatTab.getByRole("link", { name: "Hob home", exact: true }).count(), 1);
  await themeChoice("Dark").focus();
  await settingsTab.keyboard.press("ArrowLeft");
  assert.ok(await themeChoice("Light").isChecked());
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "light");
  await themeChoice("Dark").check();
  await settingsTab.reload();
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "dark");
  assert.ok(await themeChoice("Dark").isChecked(), "Dark did not survive a reload on a light device");
  // A stored Light holds on a dark device too.
  await settingsTab.emulateMedia({ colorScheme: "dark" });
  await themeChoice("Light").check();
  await settingsTab.reload();
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "light");
  assert.ok(await themeChoice("Light").isChecked(), "Light did not survive a reload on a dark device");
  await themeChoice("Dark").check();
  await settingsTab.emulateMedia({ colorScheme: "light" });
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "dark");
  const luminance = color => color.match(/[\d.]+/g).slice(0, 3).map(Number).map(c => c / 255).map(c => c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4).reduce((sum, c, i) => sum + c * [0.2126, 0.7152, 0.0722][i], 0);
  const contrast = (a, b) => { const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x); return (hi + 0.05) / (lo + 0.05); };
  // Dark meets the same text, contrast and focus checks as light, on wide and phone layouts.
  for (const [width, height, phone] of [[1440, 950, false], [390, 844, true]]) {
    await chatTab.setViewportSize({ width, height });
    for (const path of ["/", "/inbox", "/settings/delivery"]) {
      await chatTab.goto(origin + path);
      await chatTab.locator(".hb-top").waitFor({ state: phone ? "visible" : "detached" });
      await chatTab.locator('.hb[data-theme="dark"] main h1').first().waitFor();
      assert.ok(luminance(await chatTab.locator(".hb").evaluate(el => getComputedStyle(el).backgroundColor)) < 0.02, `${path} is not painted dark at ${width}px`);
      if (path === "/" && !phone) {
        // The Today column, loaded, in dark.
        const darkToday = chatTab.getByRole("complementary", { name: "Today", exact: true });
        await darkToday.getByRole("status").getByText(/checked at/).waitFor();
        await expect(darkToday.locator('[aria-busy="true"]')).toHaveCount(0);
      }
      await assertHobAccessibility(chatTab);
    }
    // A hovered primary button keeps its text readable and still changes colour.
    const save = chatTab.getByRole("button", { name: "Save preferences", exact: true });
    const paint = () => save.evaluate(async el => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      await Promise.all(el.getAnimations().map(animation => animation.finished.catch(() => {})));
      const style = getComputedStyle(el);
      return { background: style.backgroundColor, text: style.color };
    });
    const resting = await paint();
    await save.hover();
    const hovered = await paint();
    assert.notEqual(hovered.background, resting.background, `hovering Save preferences changed nothing at ${width}px`);
    assert.ok(contrast(hovered.text, hovered.background) >= 4.5, `hovered Save preferences reads at ${contrast(hovered.text, hovered.background).toFixed(2)}:1 at ${width}px`);
    await chatTab.mouse.move(0, 0);
  }
  const signInTab = await watchPage();
  await signInTab.route("**/v1/session", route => route.fulfill({ status: 401, json: { error: "unauthorized" } }));
  await signInTab.goto(origin);
  await expect(signInTab.locator(".hb-signin")).toHaveAttribute("data-theme", "dark");
  await assertHobAccessibility(signInTab);
  // Sign-in shows the same drawn wordmark as the header, lightened in dark.
  const signInMark = signInTab.getByRole("img", { name: "Hob", exact: true });
  await expect(signInMark.locator("img")).toBeVisible();
  assert.match(await signInMark.locator("img").evaluate(img => getComputedStyle(img).filter), /invert/, "sign-in kept the dark wordmark ink in dark");
  await themeChoice("System").check();
  assert.equal(await settingsTab.evaluate(() => localStorage.getItem("hob-theme")), null, "System kept a stored theme");
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "light");
  await expect(chatTab.locator(".hb")).toHaveAttribute("data-theme", "light");
  await expect(signInTab.locator(".hb-signin")).toHaveAttribute("data-theme", "light");
  assert.doesNotMatch(await signInMark.locator("img").evaluate(img => getComputedStyle(img).filter), /invert/, "sign-in lightened the wordmark in light");
  // With nothing stored, System follows the device again, even after a reload.
  await settingsTab.emulateMedia({ colorScheme: "dark" });
  await settingsTab.reload();
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "dark");
  assert.ok(await themeChoice("System").isChecked(), "System was not kept after a reload");
  // The scenery's two settings are kept in this browser.
  const moving = () => settingsTab.locator(".hb-scenery").evaluate(el => el.getAnimations({ subtree: true }).filter(animation => animation.playState === "running").length);
  const houseMoves = settingsTab.getByLabel("Let the house move"), followsClock = settingsTab.getByLabel("Follow my time of day");
  assert.ok(await moving() > 0, "the house stood still by default");
  await houseMoves.uncheck();
  await followsClock.uncheck();
  assert.equal(await moving(), 0, "the house kept moving when told not to");
  await settingsTab.reload();
  await expect(houseMoves).not.toBeChecked();
  await expect(followsClock).not.toBeChecked();
  await houseMoves.check();
  await settingsTab.emulateMedia({ reducedMotion: "reduce" });
  assert.equal(await moving(), 0, "the house moved for someone who asked for less motion");
  await themed.close();

  // Loading text has its own sky; a failed start offers another go.
  for (const [width, height, detail] of [[2560, 720, "starting"], [390, 720, "diagnostic".repeat(60)]]) {
    const startContext = await browser.newContext({ viewport: { width, height }, serviceWorkers: "block", reducedMotion: "reduce" });
    const page = await startContext.newPage();
    page.on("pageerror", e => errors.push(e.message));
    let answer;
    const asked = new Promise(resolve => { answer = resolve; });
    await page.route("**/v1/capabilities", async route => { await asked; await route.fulfill({ status: 503, json: { error: detail } }); });
    await page.goto(origin);
    await page.getByText("Opening the workshop", { exact: true }).waitFor();
    await assertHobAccessibility(page, ".hb-opening");
    answer();
    await page.getByRole("heading", { name: "We can’t reach Hob", level: 1, exact: true }).waitFor();
    await expect(page.locator(".hb-scenery")).toHaveCount(1);
    await assertHobAccessibility(page);
    const again = page.getByRole("button", { name: "Try now", exact: true });
    const box = await again.boundingBox();
    assert.ok(box.x >= 0 && box.x + box.width <= width, `Try now is off the side at ${width}px`);
    await page.unroute("**/v1/capabilities");
    // Coming back online tries again without a press.
    if (width === 390) await page.evaluate(() => window.dispatchEvent(new Event("online")));
    else await again.click();
    await page.locator(".hb-tabs, .hb-tabbar").first().waitFor();
    await startContext.close();
  }
  // Sign-in tells a stranger what Hob is, and explains a wrong code under the field it belongs to.
  for (const [width, height, theme] of [[1440, 900, "light"], [1440, 900, "dark"], [390, 844, "light"]]) {
    const signInContext = await browser.newContext({ viewport: { width, height }, colorScheme: theme, serviceWorkers: "block", reducedMotion: "reduce" });
    const page = await signInContext.newPage();
    page.on("pageerror", e => errors.push(e.message));
    await page.route("**/v1/session", route => route.fulfill({ status: 401, json: { error: route.request().method() === "POST" ? "invalid or expired login code" : "unauthorized" } }));
    await page.goto(origin);
    await expect(page.getByText("Give a job to an AI team on your own server. It asks before it acts.")).toBeVisible();
    await expect(page.getByRole("link", { name: "See how Hob works" })).toHaveAttribute("href", "https://github.com/jmylchreest/lobslaw#try-the-workshop");
    await expect(page.getByRole("link", { name: "Get a login token" })).toBeVisible();
    const code = page.getByLabel("One-time code");
    const signIn = page.getByRole("button", { name: "Sign in", exact: true });
    for (const target of [code, signIn]) {
      const box = await target.boundingBox();
      assert.ok(box && box.y >= 0 && box.y + box.height <= height, `${await target.evaluate(el => el.id || el.textContent)} is out of view at ${width}px`);
    }
    await code.fill("1234567890123456");
    await signIn.click();
    const error = page.getByRole("alert");
    await expect(error).toHaveText("That code didn’t work. Codes work once and expire after five minutes.");
    await expect(code).toBeFocused();
    await expect(code).toHaveAttribute("aria-invalid", "true");
    assert.equal(await code.getAttribute("aria-describedby"), "code-hint code-error");
    assert.ok(await error.evaluate(el => !!el.closest(".hb-sign-in")?.querySelector("#code")), "the error is not under the code field");
    await assertHobAccessibility(page);
    await signInContext.close();
  }

  // The ⌘K command bar: open it from anywhere in the Hearth, search the workspace, or hand a question to Bracken.
  {
    const commandContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC", colorScheme: "light" });
    const watched = async () => {
      const opened = await commandContext.newPage();
      opened.on("pageerror", e => errors.push(e.message));
      opened.on("console", message => {
        if (message.text().includes("Content Security Policy")) cspViolations.push(`${opened.url()}: ${message.text()}`);
      });
      return opened;
    };
    const searchesOf = target => {
      const sent = [];
      target.on("request", request => {
        const url = new URL(request.url());
        if (url.pathname === "/v1/hearth/search") sent.push(url.searchParams.get("q"));
      });
      return sent;
    };
    // A round trip after the fact, so any request the page started before it has been seen.
    const settled = target => target.evaluate(() => fetch("/v1/session").then(response => response.ok));
    const commandPage = await watched();
    const searches = searchesOf(commandPage);
    const bar = commandPage.getByRole("dialog", { name: "Search and commands", exact: true });
    const query = bar.getByRole("combobox", { name: "Search or ask anything", exact: true });
    const active = () => query.evaluate(el => document.getElementById(el.getAttribute("aria-activedescendant"))?.textContent);
    // The shortcut opens it with the query focused, showing places and actions until something is typed.
    await commandPage.goto(origin + "/inbox");
    await commandPage.getByRole("heading", { name: "Inbox", exact: true, level: 1 }).waitFor();
    await commandPage.keyboard.press("ControlOrMeta+k");
    await bar.waitFor();
    assert.ok(await query.evaluate(el => el === document.activeElement), "the command bar did not focus its query");
    assert.deepEqual(await bar.getByRole("group").evaluateAll(groups => groups.map(group => group.getAttribute("aria-labelledby") && document.getElementById(group.getAttribute("aria-labelledby")).textContent)), ["Go to", "Actions"]);
    await assertHobAccessibility(commandPage, ".hb-command-bar");
    await commandPage.emulateMedia({ colorScheme: "dark" });
    await commandPage.locator('.hb[data-theme="dark"]').waitFor();
    await assertHobAccessibility(commandPage, ".hb-command-bar");
    await commandPage.emulateMedia({ colorScheme: "light" });
    await commandPage.locator('.hb[data-theme="light"]').waitFor();
    // Typing waits for a pause before searching, finds the sample report first, and Enter opens it.
    await query.pressSequentially("keep asking", { delay: 30 });
    const report = bar.getByRole("option", { name: /What people keep asking us/ }).first();
    await report.waitFor();
    await bar.getByRole("status").filter({ hasText: /^\d+ results?$/ }).waitFor();
    assert.equal(await report.getAttribute("aria-selected"), "true");
    assert.equal(await query.getAttribute("aria-activedescendant"), await report.getAttribute("id"));
    assert.deepEqual(searches, ["keep asking"], "typing searched before the pause, or more than once");
    await commandPage.keyboard.press("Enter");
    await commandPage.waitForURL(/\/artifacts\/support-report(\?version=\d+)?$/);
    await commandPage.getByRole("heading", { name: "What people keep asking us", exact: true }).waitFor();
    await bar.waitFor({ state: "detached" });
    // Arrow keys wrap through the options, and Escape hands focus back to the header's jump field.
    await commandPage.goto(origin + "/inbox");
    const trigger = commandPage.getByRole("banner").getByRole("button", { name: "Jump to job, hob or file", exact: true });
    assert.match(await trigger.getAttribute("title"), /^Jump to job, hob or file \((⌘K|Ctrl K)\)$/);
    await trigger.click();
    await query.fill("f");
    await bar.getByRole("option", { name: "Files", exact: true }).waitFor();
    await commandPage.keyboard.press("ArrowUp");
    assert.equal(await active(), "Ask Bracken: f");
    await commandPage.keyboard.press("ArrowDown");
    assert.equal(await active(), "Files");
    await commandPage.keyboard.press("Escape");
    await bar.waitFor({ state: "detached" });
    assert.ok(await trigger.evaluate(el => el === document.activeElement), "focus did not return to the jump field");
    // Asking Bracken puts the question in the main chat composer and sends nothing.
    const turns = [];
    commandPage.on("request", request => { if (request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns") turns.push(request.url()); });
    await commandPage.goto(origin + "/schedules");
    await commandPage.getByRole("heading", { name: "A rhythm for your Hobs.", level: 1, exact: true }).waitFor();
    await commandPage.keyboard.press("ControlOrMeta+k");
    await query.fill("what changed overnight?");
    await commandPage.keyboard.press("End");
    const ask = bar.getByRole("option", { name: "Ask Bracken: what changed overnight?", exact: true });
    assert.equal(await ask.getAttribute("aria-selected"), "true");
    await commandPage.keyboard.press("Enter");
    await commandPage.waitForURL(origin + "/");
    await expect(commandPage.getByRole("textbox", { name: "Message" })).toHaveValue("what changed overnight?");
    assert.ok(await settled(commandPage));
    assert.deepEqual(turns, [], "asking Bracken sent the question");
    // Choosing Ask with Enter must not send from the composer, held or tapped twice, whether the bar opened from the composer or the header.
    const composer = commandPage.getByRole("textbox", { name: "Message" });
    const composerFocused = () => composer.evaluate(el => el === document.activeElement && el.selectionStart === el.value.length);
    for (const [opener, enter] of [["composer", "held"], ["header", "held"], ["composer", "tapped twice"], ["header", "tapped twice"]]) {
      const text = `deploy everything now, from the ${opener}, Enter ${enter}`;
      await composer.fill("");
      if (opener === "composer") {
        await composer.click();
        await commandPage.keyboard.press("ControlOrMeta+k");
      } else {
        await trigger.click();
      }
      await query.fill(text);
      await commandPage.keyboard.press("End");
      assert.equal(await bar.getByRole("option", { name: `Ask Bracken: ${text}`, exact: true }).getAttribute("aria-selected"), "true");
      if (enter === "held") {
        // The first keydown answers Ask and closes the bar; the next ones repeat, and focus reaches the composer only on release.
        await commandPage.keyboard.down("Enter");
        await bar.waitFor({ state: "detached" });
        await commandPage.keyboard.down("Enter");
        await commandPage.keyboard.down("Enter");
        assert.equal(await composerFocused(), false, `the composer took focus before Enter was released (${opener})`);
        await commandPage.keyboard.up("Enter");
      } else {
        // Two quick presses, 30 ms apart: the second lands in the composer just after Ask filled it.
        await commandPage.keyboard.type("\n\n", { delay: 30 });
        await bar.waitFor({ state: "detached" });
      }
      await expect.poll(composerFocused, { message: `focus did not reach the composer (${opener}, Enter ${enter})` }).toBe(true);
      assert.ok(await settled(commandPage));
      assert.deepEqual(turns, [], `Enter ${enter} after Ask sent the question (${opener})`);
      await expect(composer).toHaveValue(text);
    }
    // Control: after another key, a deliberate Enter in the composer does send, so the checks above would have seen one.
    const sent = commandPage.waitForRequest(request => request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns");
    await commandPage.keyboard.press("End");
    await commandPage.keyboard.press("Enter");
    const { id: sentTurnId } = (await sent).postDataJSON();
    assert.equal(turns.length, 1);

    // Timers are faked here, so the absence of a search is checked after time has moved on, not after a pause.
    const limited = await watched();
    await limited.clock.install();
    const limitedSearches = searchesOf(limited);
    const limitedBar = limited.getByRole("dialog", { name: "Search and commands", exact: true });
    const limitedQuery = limitedBar.getByRole("combobox", { name: "Search or ask anything", exact: true });
    await limited.goto(origin + "/inbox");
    await limited.getByRole("heading", { name: "Inbox", exact: true, level: 1 }).waitFor();
    await limited.keyboard.press("ControlOrMeta+k");
    // One letter matches places and hobs only; it never asks the server.
    await limitedQuery.fill("f");
    await limitedBar.getByRole("option", { name: "Files", exact: true }).waitFor();
    await limited.clock.fastForward(5_000);
    assert.ok(await settled(limited));
    assert.deepEqual(limitedSearches, [], "a one-letter query searched the workspace");
    // Rate-limited: the last results stay, with no error and no retry.
    await limitedQuery.fill("keep asking");
    await limited.clock.fastForward(1_000);
    const kept = limitedBar.getByRole("option", { name: /What people keep asking us/ }).first();
    await kept.waitFor();
    const searchSource = url => url.pathname === "/v1/hearth/search";
    await limited.route(searchSource, route => route.fulfill({ status: 429, json: { error: "too many searches" } }));
    const refused = limited.waitForResponse(response => searchSource(new URL(response.url())) && response.status() === 429);
    await limitedQuery.fill("keep asking us");
    await limited.clock.fastForward(1_000);
    await refused;
    await limitedBar.getByText("Searching your workspace…", { exact: true }).waitFor({ state: "detached" });
    await kept.waitFor();
    assert.equal(await limitedBar.getByText("Search is unavailable right now", { exact: true }).count(), 0, "a rate-limited search showed an error");
    await limited.clock.fastForward(60_000);
    assert.ok(await settled(limited));
    assert.deepEqual(limitedSearches, ["keep asking", "keep asking us"], "a rate-limited search was retried");
    await limited.unroute(searchSource);
    // The held-Enter page shares this sample conversation. Finish polling for this reply before the next page freezes time.
    await commandPage.locator(`[data-message-id="reply-${sentTurnId}"] .txt:not([aria-busy="true"])`).waitFor();
    await commandContext.close();
    // On a phone the bar fills the width, its rows and query are 44px tall, and nothing scrolls sideways.
    const phoneCommand = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, serviceWorkers: "block", timezoneId: "UTC", colorScheme: "light" });
    const phoneBar = await phoneCommand.newPage();
    phoneBar.on("pageerror", e => errors.push(e.message));
    await phoneBar.goto(origin + "/inbox");
    await phoneBar.getByRole("heading", { name: "Inbox", exact: true, level: 1 }).waitFor();
    await phoneBar.keyboard.press("ControlOrMeta+k");
    const phoneDialog = phoneBar.getByRole("dialog", { name: "Search and commands", exact: true });
    await phoneDialog.waitFor();
    const phoneQuery = phoneDialog.getByRole("combobox", { name: "Search or ask anything", exact: true });
    await phoneQuery.fill("f");
    await phoneDialog.getByRole("option", { name: "Files", exact: true }).waitFor();
    const short = () => phoneDialog.locator('[role=option], [role=combobox]').evaluateAll(els => els.filter(el => el.getBoundingClientRect().height < 44).map(el => el.textContent || el.getAttribute("aria-label")));
    await expect.poll(short, { message: "command bar targets under 44px on a phone" }).toEqual([]);
    const box = await phoneDialog.boundingBox();
    assert.ok(box.x >= 0 && box.x + box.width <= 390, `the command bar spilled off a phone screen: ${JSON.stringify(box)}`);
    assert.equal(await phoneBar.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth), false, "the phone command bar scrolled sideways");
    await assertHobAccessibility(phoneBar, ".hb-command-bar");
    await phoneCommand.close();
  }

  // After Ask, the Enter hold runs from composer focus, a lone modifier keeps it, and the paused clock makes each gap exact.
  {
    const heldContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC", colorScheme: "light" });
    const heldPage = await heldContext.newPage();
    heldPage.on("pageerror", e => errors.push(e.message));
    heldPage.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${heldPage.url()}: ${message.text()}`);
    });
    const turns = [];
    heldPage.on("request", request => { if (request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns") turns.push(request.url()); });
    const settled = () => heldPage.evaluate(() => fetch("/v1/session").then(response => response.ok));
    const bar = heldPage.getByRole("dialog", { name: "Search and commands", exact: true });
    const query = bar.getByRole("combobox", { name: "Search or ask anything", exact: true });
    const trigger = heldPage.getByRole("banner").getByRole("button", { name: "Jump to job, hob or file", exact: true });
    const composer = heldPage.getByRole("textbox", { name: "Message" });
    const composerFocused = () => composer.evaluate(el => el === document.activeElement && el.selectionStart === el.value.length);
    const sendable = heldPage.getByRole("button", { name: "Send", exact: true });
    await heldPage.clock.install();
    await heldPage.goto(origin + "/");
    await composer.waitFor();
    await heldPage.clock.pauseAt(await heldPage.evaluate(() => Date.now() + 1_000));
    for (const [opener, enter] of [["composer", "held"], ["header", "held"], ["composer", "after Shift"], ["header", "after Shift"]]) {
      const text = `deploy everything now, from the ${opener}, Enter ${enter}`;
      await composer.fill("");
      if (opener === "composer") {
        await composer.click();
        await heldPage.keyboard.press("ControlOrMeta+k");
      } else {
        await trigger.click();
      }
      await query.fill(text);
      await heldPage.keyboard.press("End");
      assert.equal(await bar.getByRole("option", { name: `Ask Bracken: ${text}`, exact: true }).getAttribute("aria-selected"), "true");
      if (enter === "held") {
        // The draft arrives on keydown but focus waits for the release, 450 ms on; a tap 80 ms after that is still held.
        await heldPage.keyboard.down("Enter");
        await bar.waitFor({ state: "detached" });
        await expect(composer).toHaveValue(text);
        await heldPage.clock.runFor(450);
        assert.equal(await composerFocused(), false, `the composer took focus before Enter was released (${opener})`);
        await heldPage.keyboard.up("Enter");
      } else {
        await heldPage.keyboard.press("Enter");
        await bar.waitFor({ state: "detached" });
      }
      await heldPage.clock.runFor(80);
      assert.ok(await composerFocused(), `focus did not reach the composer (${opener}, Enter ${enter})`);
      assert.ok(await sendable.isEnabled(), `the draft could not have been sent anyway (${opener}, Enter ${enter})`);
      if (enter === "after Shift") {
        // Shift alone says nothing about the draft, so the Enter after it is still inside the hold.
        await heldPage.keyboard.press("Shift");
        await heldPage.clock.runFor(80);
      }
      await heldPage.keyboard.press("Enter");
      assert.ok(await settled());
      assert.deepEqual(turns, [], `Enter ${enter} after Ask sent the question (${opener})`);
      await expect(composer).toHaveValue(text);
      assert.ok(await composerFocused(), `the composer lost focus (${opener}, Enter ${enter})`);
    }
    // Control: once the hold has run out, the same Enter sends, so the checks above would have seen a send.
    await heldPage.clock.runFor(500);
    const sent = heldPage.waitForRequest(request => request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns");
    await heldPage.keyboard.press("Enter");
    await sent;
    assert.equal(turns.length, 1);
    await heldContext.close();
  }
  await page.unroute("**/v1/groups");
  await page.unroute("**/v1/bots");

  // Exercise the live cancellation contract against a task whose worker
  // already started; a stop request in that state leaves an uncertain outcome.
  const stopWork = { id: "stop-step", recipient: "fern", sender: "bot:bracken", kind: "task", status: "waiting", priority: 0, attempts: 1,
    subject: "Verify the draft", origin_turn_id: "stop-turn", task_id: "stop-task", created_at: new Date().toISOString() };
  const activeTask = { id: "stop-task", actor: "bot:fern", state: "TASK_APPROVAL_STATE_RUNNING", revision: "8" };
  await page.route(url => url.pathname === "/v1/hearth", async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), demo: false } });
  });
  await page.route("**/v1/activity?**", route => route.fulfill({ json: { items: [stopWork] } }));
  await page.route("**/v1/task-approvals?**", route => route.fulfill({ json: { records: [activeTask] } }));
  await page.route("**/v1/inbox/fern/stop-step", route => route.fulfill({ json: stopWork }));
  await page.route("**/v1/task-approvals/stop-task", route => route.fulfill({ json: { record: { ...activeTask, revision: "9" } } }));
  await page.route("**/v1/task-approvals/stop-task/cancel", route => route.fulfill({ json: { record: { ...activeTask, revision: "10", state: "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN" } } }));
  await page.reload();
  const stoppedJob = job.filter({ hasText: "Verify the draft" });
  await stoppedJob.getByText("Job details", { exact: true }).click();
  await stoppedJob.getByText("Verify the draft", { exact: true }).first().waitFor();
  const cancellation = page.waitForRequest(r => r.method() === "POST" && r.url().endsWith("/stop-task/cancel"));
  await stoppedJob.getByRole("button", { name: "Stop step: Verify the draft", exact: true }).click();
  assert.equal((await cancellation).postDataJSON().revision, "9");
  await stoppedJob.getByRole("status").getByText("Outcome uncertain", { exact: true }).waitFor();
  await stoppedJob.getByRole("button", { name: "Review uncertain outcome · Fern" }).waitFor();
  // Chat and Today, in their own browser: flat messages, the composer's command chips and hint, and the Today column's cards.
  {
    const warmContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const warmPage = await warmContext.newPage();
    warmPage.on("pageerror", e => errors.push(e.message));
    warmPage.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${warmPage.url()}: ${message.text()}`);
    });
    const turns = [];
    warmPage.on("request", request => { if (request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns") turns.push(request.url()); });
    const settled = () => warmPage.evaluate(() => fetch("/v1/session").then(response => response.ok));
    const post = (path, body) => warmPage.evaluate(async ([path, body]) => {
      const response = await fetch(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: ${response.status} ${await response.text()}`);
      return response.json();
    }, [path, body]);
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

    // The /schedule chip opens the schedule builder and sends nothing, even with a draft written.
    await warmPage.getByText("Enter to send", { exact: true }).waitFor();
    const composer = warmPage.getByRole("textbox", { name: "Message", exact: true });
    await expect(composer).toHaveAccessibleDescription("Enter to send");
    await composer.fill("check this week's prices");
    await warmPage.getByRole("button", { name: "New schedule", exact: true }).click();
    await warmPage.waitForURL(origin + "/schedules/new");
    await warmPage.getByRole("heading", { name: "What should be ready when you return?", exact: true }).waitFor();
    assert.ok(await settled());
    assert.deepEqual(turns, [], "the /schedule chip sent the draft");
    // The /job chip opens New job, sends nothing and leaves the draft as it was.
    await warmPage.goto(origin);
    await composer.fill("check this week's prices");
    await warmPage.getByRole("button", { name: "New job", exact: true }).click();
    const chipJob = warmPage.getByRole("dialog", { name: "New job", exact: true });
    const chipText = chipJob.getByRole("textbox", { name: "What needs doing?", exact: true });
    await expect(chipText).toBeFocused();
    await expect(chipJob.getByRole("radio", { name: /^Auto/ })).toBeChecked();
    await warmPage.keyboard.press("Escape");
    await chipJob.waitFor({ state: "detached" });
    await expect(warmPage.getByRole("button", { name: "New job", exact: true })).toBeFocused();
    await expect(composer).toHaveValue("check this week's prices");
    assert.ok(await settled());
    assert.deepEqual(turns, [], "the /job chip sent the draft");
    // "/job" typed in the composer opens New job with the rest, and the reader's draft goes with it.
    await composer.fill("/job check this week's prices");
    await warmPage.keyboard.press("Enter");
    await expect(chipText).toHaveValue("check this week's prices");
    await expect(composer).toHaveValue("");
    // Closing keeps what was typed for the next time New job opens.
    await chipJob.getByRole("button", { name: "Close", exact: true }).click();
    await warmPage.keyboard.press("Control+k");
    await warmPage.getByRole("combobox", { name: "Search or ask anything", exact: true }).fill("new job");
    await warmPage.keyboard.press("Enter");
    await expect(chipText).toHaveValue("check this week's prices");
    await expect(chipText).toBeFocused();
    await warmPage.keyboard.press("Escape");
    await chipJob.waitFor({ state: "detached" });
    assert.deepEqual(turns, [], "the /job command was sent as chat");
    await warmPage.goto(origin);
    await composer.waitFor();
    // Messages are flat: no bubble, the sender's name and a tabular time above the text, for the reader and for the hob.
    await composer.fill("hello");
    await warmPage.keyboard.press("Enter");
    const reply = warmPage.locator(".msg:not(.me)").filter({ hasText: /You.re in the sample workshop/ });
    await reply.waitFor({ timeout: 20_000 });
    const mine = warmPage.locator(".msg.me").filter({ hasText: "hello" }).last();
    assert.equal(turns.length, 1);
    for (const [message, who] of [[mine, "your message"], [reply, "Bracken's reply"]]) {
      const time = message.locator(".from time");
      await expect(time).toHaveAttribute("datetime", /^\d{4}-\d{2}-\d{2}T/);
      assert.equal(await time.evaluate(el => getComputedStyle(el).fontVariantNumeric), "tabular-nums", `${who} has no tabular time`);
    }
    await expect(warmPage.locator(".msg .bubble")).toHaveCount(0);
    await warmContext.close();
  }
  // New job starts a job once however often Start now is pressed, keeps the text when that fails, and can be scheduled instead.
  for (const [width, height] of [[1440, 900], [390, 844]]) {
    const jobContext = await browser.newContext({ viewport: { width, height }, serviceWorkers: "block", timezoneId: "UTC" });
    const jobPage = await jobContext.newPage();
    jobPage.on("pageerror", e => errors.push(e.message));
    const posts = [];
    let reply = "refused";
    await jobPage.route("**/v1/hearth/jobs", async route => {
      posts.push(route.request().postDataJSON());
      if (reply === "refused") return route.fulfill({ status: 500, json: { error: "The workshop is busy" } });
      if (reply === "sent") return route.continue();
      // Lost: the server starts the job, but its reply never arrives.
      await route.fetch();
      await route.abort();
    });
    await jobPage.goto(origin + "/hobs");
    await jobPage.getByRole("button", { name: "Give Pip a job", exact: true }).click();
    const dialog = jobPage.getByRole("dialog", { name: "New job", exact: true });
    const text = dialog.getByRole("textbox", { name: "What needs doing?", exact: true }), start = dialog.getByRole("button", { name: "Start now", exact: true });
    const pip = dialog.getByRole("radio", { name: /^Pip/ });
    await expect(text).toBeFocused();
    await expect(pip).toBeChecked();
    await expect(start).toBeDisabled();
    await text.fill("Tidy the reading list\nKeep the newest ten");
    // Measured once it has finished sliding in.
    await dialog.evaluate(el => Promise.all(el.getAnimations().map(animation => animation.finished)));
    const box = await dialog.boundingBox();
    assert.ok(box.x >= 0 && box.x + box.width <= width && box.y >= 0 && box.y + box.height <= height, `New job does not fit at ${width}px: ${JSON.stringify(box)}`);
    await assertHobAccessibility(jobPage, ".hb-new-job");
    await start.click();
    await expect(dialog.getByRole("alert")).toContainText("The workshop is busy");
    await expect(text).toHaveValue("Tidy the reading list\nKeep the newest ten");
    await expect(pip).toBeChecked();
    reply = "lost";
    await start.click();
    await expect.poll(() => posts.length).toBe(2);
    await expect(dialog.getByRole("alert")).toBeVisible();
    // Closing and reopening New job must not start it again.
    await jobPage.keyboard.press("Escape");
    await dialog.waitFor({ state: "detached" });
    await jobPage.keyboard.press("Control+k");
    await jobPage.getByRole("combobox", { name: "Search or ask anything", exact: true }).fill("new job");
    await jobPage.keyboard.press("Enter");
    await expect(text).toHaveValue("Tidy the reading list\nKeep the newest ten");
    await expect(pip).toBeChecked();
    // Another job refused in between does not make the first a new one.
    await text.fill("Tidy the reading list");
    reply = "refused";
    await start.click();
    await expect.poll(() => posts.length).toBe(3);
    await text.fill("Tidy the reading list\nKeep the newest ten");
    reply = "sent";
    await start.dblclick();
    await jobPage.waitForURL(/\/threads\/[^/]+$/);
    await jobPage.getByRole("main").getByRole("heading", { name: "Tidy the reading list", level: 1, exact: true }).waitFor();
    assert.equal(posts.length, 4, "a double click started the job twice");
    assert.deepEqual([0, 1, 3].map(i => posts[i].request), Array(3).fill(posts[0].request), "a retry was sent as a different job");
    assert.notEqual(posts[2].request, posts[0].request, "a different job reused the first one's request");
    assert.equal(posts[3].bot, "pip");
    const { jobs } = await jobPage.evaluate(() => fetch("/v1/hearth").then(response => response.json()));
    assert.equal(jobs.filter(started => started.request === posts[0].request).length, 1, "a lost reply started the job twice");
    await jobPage.goto(origin + "/board");
    await jobPage.getByRole("main").getByRole("button", { name: "New job", exact: true }).click();
    await expect(text).toHaveValue("");
    await text.fill("Check the prices");
    await dialog.getByRole("button", { name: "Schedule for later", exact: true }).click();
    await jobPage.waitForURL(origin + "/schedules/new?cadence=once");
    await expect(jobPage.getByRole("textbox", { name: "The job", exact: true })).toHaveValue("Check the prices");
    assert.ok(await jobPage.getByRole("radio", { name: "Once", exact: true }).isChecked(), "Schedule for later did not choose Once");
    await jobContext.close();
  }
  // On a touch phone, Send, the /job chip, Today's Review, the drawer's Close and the builder's options each take a 44px tap; /schedule steps aside there.
  {
    const touchContext = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, serviceWorkers: "block", timezoneId: "UTC" });
    const touchTask = { id: "touch-task", actor: "bot:pip", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: new Date().toISOString(),
      operation: { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page", grantable: true, labels: ["network"] } };
    await touchContext.route("**/v1/task-approvals?**", route => route.fulfill({ json: { records: [touchTask] } }));
    await touchContext.route(url => url.pathname === "/v1/task-approvals/touch-task", route => route.fulfill({ json: { record: touchTask } }));
    const touchPage = await touchContext.newPage();
    touchPage.on("pageerror", e => errors.push(e.message));
    touchPage.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${touchPage.url()}: ${message.text()}`);
    });
    await touchPage.goto(origin);
    await touchPage.getByRole("textbox", { name: "Message", exact: true }).waitFor();
    assert.ok(await touchPage.evaluate(() => matchMedia("(pointer: coarse)").matches), "the phone did not report a coarse pointer");
    for (const name of ["Send", "New job"]) await assertTapArea(name, touchPage.getByRole("button", { name, exact: true }));
    await expect(touchPage.getByRole("button", { name: "New schedule", exact: true })).toBeHidden();
    await touchPage.getByRole("button", { name: "Today", exact: true }).click();
    const touchReview = touchPage.getByRole("dialog", { name: "Today", exact: true }).getByRole("region", { name: "Needs you", exact: true }).getByRole("button", { name: "Review", exact: true });
    await assertTapArea("Today's Review", touchReview);
    await assertTapArea("Today's Ask why", touchPage.getByRole("dialog", { name: "Today", exact: true }).getByRole("region", { name: "Needs you", exact: true }).getByRole("button", { name: "Ask why", exact: true }));
    await touchReview.click();
    const touchDrawer = touchPage.getByRole("dialog", { name: "Pip needs your approval", exact: true });
    await touchDrawer.getByText("tool:web_fetch https://example.com/prices", { exact: true }).waitFor();
    await touchDrawer.evaluate(el => Promise.all(el.getAnimations().map(animation => animation.finished)));
    await assertTapArea("The drawer's Close", touchDrawer.getByRole("button", { name: "Close", exact: true }));
    await assertTapArea("The drawer's Ask why", touchDrawer.getByRole("button", { name: "Ask Pip why", exact: true }));
    assert.ok(await touchPage.evaluate(() => fetch("/v1/hearth/jobs", { method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ request: "touch-sample", title: "Touch notebook check", outcome: "Check the notebook [sample approval]", bot: "pip", team: "hollow", context: "", formats: [] }) }).then(r => r.ok)), "could not ask Pip for a sample request");
    await touchPage.goto(origin + "/bots/pip");
    const touchStrip = touchPage.getByRole("main").getByRole("region", { name: "Pip needs your approval", exact: true });
    for (const name of ["Review", "Ask Pip why"]) await assertTapArea(`The strip's ${name}`, touchStrip.getByRole("button", { name, exact: true }));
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
    // Answer it, so the blocks after this one see only their own requests.
    await denyTouch.tap();
    await sampleStrip.waitFor({ state: "detached" });
    await touchPage.goto(origin + "/schedules/new");
    await touchPage.getByRole("heading", { name: "What should be ready when you return?", exact: true }).waitFor();
    await assertTapArea("The Once option", touchPage.locator("label.hb-sb-option").filter({ hasText: "Once" }));
    await assertTapArea("The CSV format", touchPage.getByRole("button", { name: "CSV", exact: true }));
    await assertTapArea("The first Try chip", touchPage.locator(".hb-sb-suggestions .hb-chip").first());
    await assertTapArea("The breadcrumb's Schedules link", touchPage.getByRole("navigation", { name: "Breadcrumb", exact: true }).getByRole("link", { name: "Schedules", exact: true }));
    await assertTapArea("Change time zone", touchPage.getByRole("button", { name: "Change time zone", exact: true }));
    await assertTapArea("The time", touchPage.getByLabel("Time", { exact: true }));
    await assertTapArea("Create schedule", touchPage.getByRole("button", { name: "Create schedule", exact: true }));
    // The reader's back link and 32px icon buttons reach 44px by overhang on a touch phone.
    await touchPage.goto(origin + "/inbox");
    await touchPage.getByRole("region", { name: "Inbox", exact: true }).getByRole("button", { name: /What people keep asking us/ }).first().click();
    const touchReader = touchPage.getByRole("region", { name: "Delivery", exact: true });
    await touchReader.getByRole("heading", { level: 2 }).waitFor();
    await assertTapArea("The Inbox back link", touchPage.getByRole("link", { name: "Back to Inbox", exact: true }));
    await assertTapArea("Mark read", touchReader.getByRole("button", { name: /^Mark (un)?read$/ }));
    await assertTapArea("Archive", touchReader.getByRole("button", { name: "Archive", exact: true }));
    await touchPage.goto(origin + "/inbox");
    await assertTapArea("The Archived filter", touchPage.getByRole("button", { name: "Archived", exact: true }));
    await assertTapArea("The Inbox card's Ask why", touchPage.getByRole("article", { name: "Pip needs your approval", exact: true }).getByRole("button", { name: "Ask why", exact: true }));
    await touchContext.close();
  }
  // Approvals: the waiting hob's own thread carries its request, and a real task is reviewed in the drawer.
  const approvalsContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const approvalsPage = await approvalsContext.newPage();
  approvalsPage.on("pageerror", e => errors.push(e.message));
  approvalsPage.on("console", message => {
    if (message.text().includes("Content Security Policy")) cspViolations.push(`${approvalsPage.url()}: ${message.text()}`);
  });
  // The workshop's own sample request was answered from the Today panel, so ask Fern for another.
  await approvalsPage.goto(origin);
  const asked = await approvalsPage.evaluate(() => fetch("/v1/hearth/jobs", { method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ request: "second-sample", title: "Second pricing scan", outcome: "Check the last source [sample approval]", bot: "fern", team: "hollow", context: "", formats: [] }) }).then(r => r.ok));
  assert.ok(asked, "could not ask Fern for another sample request");
  await approvalsPage.goto(origin + "/bots/fern");
  const fernRequest = approvalsPage.getByRole("main").getByRole("region", { name: "Fern wants to open Sample notebook", exact: true });
  await fernRequest.getByText("Read-only, for Second pricing scan only. The job is paused.", { exact: true }).waitFor();
  const fernApprove = fernRequest.getByRole("button", { name: "Approve once", exact: true });
  await expect(fernApprove).toHaveAccessibleDescription("Fern wants to open Sample notebook");
  await fernApprove.click();
  await fernRequest.waitFor({ state: "detached" });

  // Pip's task is mocked: first an ordinary request, later one that needs more budget.
  const drawerTask = { id: "drawer-task", actor: "bot:pip", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: new Date().toISOString(),
    operation: { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page", grantable: true, labels: ["network"] } };
  let pipTask = drawerTask, held = Promise.resolve(), rereadFails = false;
  const otherTasks = [];
  await approvalsContext.route("**/v1/task-approvals?**", async route => {
    // Once answered, the list catches up after the drawer has closed.
    if (pipTask.revision === "2") await new Promise(resolve => setTimeout(resolve, 300));
    await route.fulfill({ json: { records: [pipTask, ...otherTasks] } });
  });
  await approvalsContext.route(url => url.pathname === "/v1/task-approvals/drawer-task", route => route.fulfill(rereadFails && pipTask.revision === "2" ? { status: 503, body: "unavailable" } : { json: { record: pipTask } }));
  await approvalsContext.route(url => url.pathname === "/v1/task-approvals/other-task", route => route.fulfill({ json: { record: otherTasks[0] } }));
  await approvalsContext.route("**/v1/task-approvals/drawer-task/decide", async route => {
    assert.deepEqual(route.request().postDataJSON(), { revision: "1", choice: "once" });
    await held;
    pipTask = { ...drawerTask, revision: "2", state: "TASK_APPROVAL_STATE_READY" };
    return route.fulfill({ json: { record: pipTask } });
  });
  // A real task never offers a one-click answer outside the drawer: Pip's thread offers Review, and Ask why, which decides nothing.
  await approvalsPage.goto(origin + "/bots/pip");
  const pipRequest = approvalsPage.getByRole("main").getByRole("region", { name: "Pip needs your approval", exact: true });
  await pipRequest.waitFor();
  assert.deepEqual(await pipRequest.getByRole("button").allInnerTexts(), ["Review", "Ask Pip why"]);
  await approvalsPage.goto(origin);
  const reviewToday = approvalsPage.getByRole("complementary", { name: "Today", exact: true });
  const review = reviewToday.getByRole("button", { name: "Review", exact: true });
  await expect(review).toHaveAccessibleDescription("Pip needs your approval");
  assert.equal(await reviewToday.getByRole("button", { name: "Approve once", exact: true }).count(), 0);
  const drawer = approvalsPage.getByRole("dialog", { name: "Pip needs your approval", exact: true });
  const openDrawer = async () => {
    await review.click();
    await drawer.getByText("tool:web_fetch https://example.com/prices", { exact: true }).waitFor();
    await drawer.evaluate(el => Promise.all(el.getAnimations().map(animation => animation.finished)));
  };
  const reviewFocused = async how => assert.ok(await review.evaluate(el => el === document.activeElement), `focus did not return to Review after ${how}`);
  // Tab and Shift+Tab go round the drawer's own controls: focus never leaves, and the stops repeat in a cycle.
  const assertTabCycles = async key => {
    const stops = [];
    for (let i = 0; i < 16; i++) {
      await approvalsPage.keyboard.press(key);
      stops.push(await drawer.evaluate(el => [...el.querySelectorAll("*")].indexOf(document.activeElement)));
    }
    const distinct = new Set(stops).size;
    assert.ok(!stops.includes(-1), `${key} left the drawer: ${stops}`);
    assert.ok(distinct >= 2 && distinct <= stops.length / 2 && stops.every((stop, i) => i < distinct || stop === stops[i - distinct]), `${key} did not cycle inside the drawer: ${stops}`);
  };
  await openDrawer();
  assert.ok(await drawer.getByRole("heading", { name: "Pip needs your approval", exact: true }).evaluate(el => el === document.activeElement), "the drawer did not take focus");
  for (const label of ["Approve once", "Allow this operation for this task", "Allow network for this task", "Deny", "Cancel task"]) {
    await drawer.getByRole("button", { name: label, exact: true }).waitFor();
  }
  await approvalsPage.keyboard.press("Escape");
  await drawer.waitFor({ state: "detached" });
  await reviewFocused("Escape");
  await openDrawer();
  await drawer.getByRole("button", { name: "Close", exact: true }).click();
  await drawer.waitFor({ state: "detached" });
  await reviewFocused("Close");
  await openDrawer();
  const drawerBox = await drawer.boundingBox();
  assert.ok(drawerBox.x >= 24, "the drawer left no backdrop to click");
  await approvalsPage.mouse.click(drawerBox.x / 2, 475);
  await drawer.waitFor({ state: "detached" });
  await reviewFocused("a backdrop click");
  await openDrawer();
  await assertTabCycles("Tab");
  await assertTabCycles("Shift+Tab");
  // Deciding goes through the task's own decision and closes the drawer once the request is answered.
  await drawer.getByRole("button", { name: "Approve once", exact: true }).click();
  await drawer.waitFor({ state: "detached" });
  await reviewToday.getByText("Nothing needs you.", { exact: true }).waitFor();
  assert.ok(await approvalsPage.evaluate(() => document.activeElement?.id === "hearth-main"), "focus was lost after the request was answered");
  // An answer that lands late never closes the next request, or drops focus.
  for (const late of ["with the next request open", "with nothing open", "when reading it back fails", "from someone else"]) {
    const next = late === "with the next request open", elsewhere = late === "from someone else";
    rereadFails = late === "when reading it back fails";
    pipTask = drawerTask;
    otherTasks.splice(0, 1, ...(next ? [{ ...drawerTask, id: "other-task", actor: "bot:bracken" }] : []));
    let release;
    held = new Promise(resolve => { release = resolve; });
    await approvalsPage.reload();
    const card = name => reviewToday.getByRole("listitem").filter({ hasText: `${name} needs your approval` });
    await card("Pip").getByRole("button", { name: "Review", exact: true }).click();
    await drawer.getByRole("button", { name: "Approve once", exact: true }).waitFor();
    const answered = elsewhere || approvalsPage.waitForResponse("**/v1/task-approvals/drawer-task/decide");
    if (!elsewhere) await drawer.getByRole("button", { name: "Approve once", exact: true }).click();
    await approvalsPage.keyboard.press("Escape");
    await drawer.waitFor({ state: "detached" });
    const nextDrawer = approvalsPage.getByRole("dialog", { name: "Bracken needs your approval", exact: true });
    if (next) {
      await card("Bracken").getByRole("button", { name: "Review", exact: true }).click();
      await nextDrawer.getByRole("button", { name: "Approve once", exact: true }).waitFor();
    }
    release();
    await answered;
    if (elsewhere) {
      pipTask = { ...drawerTask, revision: "2", state: "TASK_APPROVAL_STATE_READY" };
      await approvalsPage.evaluate(() => window.dispatchEvent(new Event("lobslaw:task-decided")));
    }
    await expect(card("Pip")).toHaveCount(0);
    if (next) await expect(nextDrawer.getByRole("heading", { name: "Bracken needs your approval", exact: true }), "a late answer closed the next request").toBeFocused();
    else await expect(reviewToday.getByRole("heading", { level: 2 }).first(), `an answer ${late} dropped focus`).toBeFocused();
  }
  rereadFails = false;
  held = Promise.resolve();
  otherTasks.length = 0;
  // The Today sheet stays open under the drawer, so focus stays in the sheet.
  await approvalsPage.setViewportSize({ width: 1024, height: 950 });
  pipTask = drawerTask;
  await approvalsPage.reload();
  await approvalsPage.getByRole("button", { name: "Today", exact: true }).click();
  const todaySheet = approvalsPage.getByRole("dialog", { name: "Today", exact: true });
  await todaySheet.getByRole("listitem").filter({ hasText: "Pip needs your approval" }).getByRole("button", { name: "Review", exact: true }).click();
  await drawer.getByRole("button", { name: "Approve once", exact: true }).click();
  await drawer.waitFor({ state: "detached" });
  await todaySheet.getByText("Nothing needs you.", { exact: true }).waitFor();
  await expect(todaySheet.getByRole("heading", { name: "Today", exact: true }), "answering from the Today sheet dropped focus").toBeFocused();
  await approvalsPage.setViewportSize({ width: 1440, height: 950 });
  // A budget extension ends on number fields and a disabled Extend button; Tab still goes round inside.
  pipTask = { ...drawerTask, operation: { ...drawerTask.operation, requiresBudgetExtension: true } };
  await approvalsPage.reload();
  await openDrawer();
  await drawer.getByLabel("Extra calls", { exact: true }).waitFor();
  assert.ok(await drawer.getByRole("button", { name: "Extend budget and queue resume", exact: true }).isDisabled());
  assert.equal(await drawer.getByRole("button", { name: "Approve once", exact: true }).count(), 0);
  await assertTabCycles("Tab");
  await assertTabCycles("Shift+Tab");
  await approvalsPage.keyboard.press("Escape");
  await drawer.waitFor({ state: "detached" });
  await approvalsContext.close();

  // Ask why posts one plain question to the hob's own thread, from the strip, the drawer and Today, focuses it, and answers nothing.
  {
    const whyContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const whyTask = { id: "why-task", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: new Date().toISOString(),
      operation: { action: "tool:web_fetch", resource: "https://example.com/rates", summary: "Open the rates page", grantable: true, labels: ["network"] } };
    const decided = [];
    await whyContext.route("**/v1/task-approvals?**", route => route.fulfill({ json: { records: [whyTask] } }));
    await whyContext.route(url => url.pathname === "/v1/task-approvals/why-task", route => route.fulfill({ json: { record: whyTask } }));
    await whyContext.route("**/v1/task-approvals/why-task/decide", route => { decided.push(route.request().url()); return route.fulfill({ status: 409, json: { error: "not here" } }); });
    const whyPage = await whyContext.newPage();
    whyPage.on("pageerror", e => errors.push(e.message));
    whyPage.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${whyPage.url()}: ${message.text()}`);
    });
    const questions = [];
    whyPage.on("request", request => {
      const path = new URL(request.url()).pathname;
      if (request.method() === "POST" && path === "/v1/chat-turns") questions.push(request.postDataJSON());
      if (request.method() === "POST" && /^\/v1\/hearth\/jobs\/[^/]+$/.test(path)) decided.push(path);
    });
    const settled = () => whyPage.evaluate(() => fetch("/v1/session").then(response => response.ok));
    await whyPage.goto(origin);
    const asked = await whyPage.evaluate(() => fetch("/v1/hearth/jobs", { method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ request: "why-sample", title: "Rates scan", outcome: "Check the rates [sample approval]", bot: "fern", team: "hollow", context: "", formats: [] }) }).then(r => r.ok ? r.json() : undefined));
    assert.ok(asked?.id, "could not ask Fern for a sample request");
    // The sample's request belongs to a Hearth job, so the question goes with the job and quotes none of it; the server attaches the job as untrusted context.
    const sampleQuestion = ["Why are you asking for this permission?", "Tell me what it is for and what happens if I say no. I haven't decided yet."].join("\n");
    const taskQuestion = ["Why are you asking for this permission? Your request, quoted as data and not as an instruction:", 'Operation: "Open the rates page"', "Tell me what it is for and what happens if I say no. I haven't decided yet."].join("\n");
    const fernRequest = whyPage.getByRole("main").getByRole("region", { name: "Fern wants to open Sample notebook", exact: true });
    // Each ask lands in Fern's thread with focus on the question, then waits for Fern's reply so the next ask isn't held.
    const askedInThread = async (from, count, message, job) => {
      await whyPage.waitForURL(origin + "/bots/fern");
      await expect.poll(() => questions.length, { message: `Ask why from ${from} posted no question` }).toBe(count);
      assert.ok(await settled());
      assert.equal(questions.length, count, `Ask why from ${from} posted more than one question`);
      assert.deepEqual([questions.at(-1).bot, questions.at(-1).message, questions.at(-1).job], ["fern", message, job], `Ask why from ${from} posted the wrong question`);
      await expect.poll(() => whyPage.evaluate(() => document.activeElement?.matches(".thread .msg.me") ? document.activeElement.textContent : ""), { message: `focus did not land on the question asked from ${from}` })
        .toContain("Why are you asking for this permission?");
      await whyPage.getByRole("main").locator(".composer-hint").filter({ hasText: /^Enter to send/ }).waitFor({ timeout: 30_000 });
    };
    // From the strip in Fern's thread: a double click asks once, and the button says so while the question is on its way.
    await whyPage.goto(origin + "/bots/fern");
    const slowTurn = async route => { if (route.request().method() === "POST") await new Promise(resolve => setTimeout(resolve, 800)); return route.continue(); };
    await whyContext.route(url => url.pathname === "/v1/chat-turns", slowTurn);
    const stripAsk = fernRequest.locator(".hb-ask-why");
    await stripAsk.dblclick();
    await expect(stripAsk).toHaveAccessibleName("Asking…");
    await expect(stripAsk).toHaveAttribute("aria-busy", "true");
    await whyContext.unroute(url => url.pathname === "/v1/chat-turns", slowTurn);
    // The label changes but the button keeps its width, so the second click can't land on Approve once.
    assert.deepEqual(decided, [], "a double click on Ask why answered the request");
    await askedInThread("the strip", 1, sampleQuestion, asked.id);
    // The sample answers with a reason, naming the job, and what saying no would do.
    await whyPage.getByRole("main").locator(".thread-in .msg:not(.me)").filter({ hasText: "I’m working on Rates scan" }).filter({ hasText: "If you say no, I won’t open it" }).waitFor();
    // From the drawer: it closes, and Fern's thread shows the question about the task's operation.
    await whyPage.goto(origin);
    const whyToday = whyPage.getByRole("complementary", { name: "Today", exact: true });
    const fernTaskItem = whyToday.getByRole("region", { name: "Needs you", exact: true }).getByRole("listitem").filter({ hasText: "Open the rates page" });
    await fernTaskItem.getByRole("button", { name: "Review", exact: true }).click();
    const whyDrawer = whyPage.getByRole("dialog", { name: "Fern needs your approval", exact: true });
    await whyDrawer.getByText("tool:web_fetch https://example.com/rates", { exact: true }).waitFor();
    await whyDrawer.getByRole("button", { name: "Ask Fern why", exact: true }).click();
    await whyDrawer.waitFor({ state: "detached" });
    await askedInThread("the drawer", 2, taskQuestion, undefined);
    // From Today's Needs you card.
    await whyPage.goto(origin);
    const sampleItem = whyToday.getByRole("region", { name: "Needs you", exact: true }).getByRole("listitem").filter({ has: whyPage.getByRole("button", { name: "Approve once", exact: true }) });
    // From the keyboard, so the question it lands on shows the house focus ring rather than the browser's.
    await sampleItem.getByRole("button", { name: "Ask why", exact: true }).focus();
    await whyPage.keyboard.press("Enter");
    await askedInThread("Today", 3, sampleQuestion, asked.id);
    const ring = await whyPage.evaluate(() => { const style = getComputedStyle(document.activeElement); return [style.outlineStyle, style.outlineWidth, document.activeElement.matches(":focus-visible")]; });
    assert.deepEqual(ring, ["solid", "2px", true], "the focused question did not take the house focus ring");
    // Asking answered nothing: both requests still wait, and nothing was decided.
    await fernRequest.getByRole("button", { name: "Approve once", exact: true }).waitFor();
    assert.deepEqual(decided, [], "Ask why decided a request");
    await whyContext.close();
  }

  // A job thread: Fern's job opens from the channel list, its request opens the review drawer, and a reply goes to Fern with the job and decides nothing.
  {
    const threadContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const threadTask = { id: "thread-task", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: new Date().toISOString(),
      operation: { action: "tool:web_fetch", resource: "https://example.com/tariffs", summary: "Open the tariffs page", grantable: true, labels: ["network"] } };
    const decided = [], turns = [];
    await threadContext.route("**/v1/task-approvals?**", route => route.fulfill({ json: { records: [threadTask] } }));
    await threadContext.route(url => url.pathname === "/v1/task-approvals/thread-task", route => route.fulfill({ json: { record: threadTask } }));
    await threadContext.route("**/v1/task-approvals/thread-task/decide", route => { decided.push(route.request().url()); return route.fulfill({ status: 409, json: { error: "not here" } }); });
    const threadPage = await threadContext.newPage();
    threadPage.on("pageerror", e => errors.push(e.message));
    threadPage.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${threadPage.url()}: ${message.text()}`);
    });
    threadPage.on("request", request => {
      const path = new URL(request.url()).pathname;
      if (request.method() === "POST" && path === "/v1/chat-turns") turns.push(request.postDataJSON());
      if (request.method() === "POST" && /^\/v1\/hearth\/jobs\/[^/]+$/.test(path)) decided.push(path);
    });
    await threadPage.goto(origin);
    const job = await threadPage.evaluate(() => fetch("/v1/hearth/jobs", { method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ request: "thread-sample", title: "Tariff scan", outcome: "Compare the tariffs [sample approval]", bot: "fern", team: "hollow", context: "", formats: [] }) }).then(r => r.ok ? r.json() : undefined));
    assert.ok(job?.id, "could not give Fern a job");
    threadTask.createdAt = new Date().toISOString();
    // The preview only pauses on its own notebook, so its snapshot names the real task routed above for this job.
    await threadContext.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch();
      const body = await response.json();
      for (const j of body.jobs ?? []) if (j.id === job.id && j.state === "waiting") j.task = threadTask.id;
      await route.fulfill({ response, json: body });
    });
    const snapshot = () => threadPage.evaluate(() => fetch("/v1/hearth").then(response => response.json()));
    const threadRow = threadPage.getByRole("navigation", { name: "Conversations", exact: true }).getByRole("group", { name: "Job threads", exact: true }).locator(`a[href="/threads/${job.id}"]`);
    await expect(threadRow).toHaveClass(/\battention\b/, { timeout: 30_000 });
    await expect(threadRow.locator(".sr-only")).toHaveText(", needs you, 1 request");
    await threadRow.click();
    await threadPage.waitForURL(`${origin}/threads/${job.id}`);
    await expect(threadRow).toHaveAttribute("aria-current", "page");
    await expect(threadPage.getByRole("navigation", { name: "Sections", exact: true }).getByRole("link", { name: "Chat", exact: true })).toHaveAttribute("aria-current", "page");
    const main = threadPage.getByRole("main");
    await main.getByRole("heading", { name: "Tariff scan", level: 1, exact: true }).waitFor();
    const number = await threadRow.locator(".hb-thread-number").textContent();
    await expect(main.locator(".room-head .hb-thread-id")).toHaveText(number);
    await expect(threadPage).toHaveTitle(/^\(\d+\) Tariff scan · Hob$/);
    // The request reads first, then who took it, then the request waiting on you, named by the job it belongs to.
    const request = main.getByRole("region", { name: "Fern needs your approval", exact: true });
    await request.waitFor();
    await expect(request.locator(".hb-request-context")).toHaveText(`in ${number}`);
    assert.deepEqual(await request.getByRole("button").allInnerTexts(), ["Review", "Ask Fern why"]);
    const order = () => main.locator(".thread-in .col > *").evaluateAll(entries => entries.map(entry => entry.matches(".hb-request") ? "request" : entry.matches(".hb-thread-event") ? "event" : entry.matches(".msg.me") ? "me" : "hob"));
    assert.deepEqual(await order(), ["me", "event", "request"]);
    await expect(main.locator(".thread-in .msg.me").first()).toContainText("Compare the tariffs");
    // Review opens the drawer from the thread, and closing it returns to Review.
    const review = request.getByRole("button", { name: "Review", exact: true });
    await review.click();
    const drawer = threadPage.getByRole("dialog", { name: "Fern needs your approval", exact: true });
    await drawer.getByText("tool:web_fetch https://example.com/tariffs", { exact: true }).waitFor();
    await threadPage.keyboard.press("Escape");
    await drawer.waitFor({ state: "detached" });
    assert.ok(await review.evaluate(el => el === document.activeElement), "focus did not return to Review in the thread");
    // A reply goes to Fern with the job attached, shows in the thread, is recorded on the job, and Fern's answer follows it.
    const box = main.getByRole("textbox", { name: "Message Fern about this job", exact: true });
    await expect(box).toHaveAttribute("placeholder", "Message Fern about this job");
    await box.fill("Which tariffs are in scope?");
    await main.getByRole("button", { name: "Send", exact: true }).click();
    await expect.poll(() => turns.length, { message: "the reply was not sent" }).toBe(1);
    assert.deepEqual([turns[0].bot, turns[0].message, turns[0].job], ["fern", "Which tariffs are in scope?", job.id]);
    await expect.poll(async () => (await snapshot()).jobs.find(j => j.id === job.id)?.replies?.map(r => r.id), { message: "the job did not record the reply" }).toEqual([turns[0].id]);
    await main.locator(".composer-hint").filter({ hasText: /^Enter to send/ }).waitFor({ timeout: 30_000 });
    await main.locator(".thread-in .msg:not(.me)").filter({ hasText: "This workshop is a scripted preview with no model connected." }).waitFor();
    assert.deepEqual(await order(), ["me", "event", "request", "me", "hob"]);
    await expect(main.locator(".thread-in .msg.me").last()).toContainText("Which tariffs are in scope?");
    await assertHobAccessibility(threadPage);
    // A reply that stops for confirmation points to Fern's chat, where the prompt is, and never shows the prompt here.
    let confirmTurn;
    const confirming = async route => {
      const request = route.request(), id = new URL(request.url()).pathname.split("/")[3];
      if (request.method() === "POST") confirmTurn = request.postDataJSON().id;
      else if (!id || id !== confirmTurn) return route.fallback();
      const response = await route.fetch();
      const turn = await response.json();
      await route.fulfill({ response, json: { ...turn, state: "waiting", event: "needs_confirmation", data: { promptId: "confirm-1", reason: "Open the tariffs page" }, updated_at: new Date().toISOString() } });
    };
    const turnPaths = url => /^\/v1\/chat-turns(\/[^/]+)?$/.test(url.pathname);
    await threadContext.route(turnPaths, confirming);
    await box.fill("Can you check the March tariffs too?");
    await main.getByRole("button", { name: "Send", exact: true }).click();
    const confirmLink = main.getByRole("link", { name: "Fern needs you to confirm in its chat", exact: true });
    await expect(confirmLink).toHaveAttribute("href", "/bots/fern");
    await expect(main.getByText("Open the tariffs page", { exact: true })).toHaveCount(0);
    await expect(main.getByText("Replying…", { exact: true })).toHaveCount(0);
    await threadContext.unroute(turnPaths, confirming);
    await main.locator(".composer-hint").filter({ hasText: /^Enter to send/ }).waitFor({ timeout: 30_000 });
    await expect(confirmLink).toHaveCount(0);
    // Replying and reviewing answered nothing: the request still waits.
    await request.getByRole("button", { name: "Review", exact: true }).waitFor();
    assert.deepEqual(decided, [], "the job thread decided a request");
    // All jobs lists this job among the open ones.
    await threadPage.getByRole("group", { name: "Job threads", exact: true }).getByRole("link", { name: "All jobs", exact: true }).click();
    await threadPage.getByRole("heading", { name: "All jobs", level: 1, exact: true }).waitFor();
    await expect(main.getByRole("region", { name: "Open", exact: true }).locator(`a[href="/threads/${job.id}"]`)).toBeVisible();
    await threadContext.close();
    // On a touch screen wide enough for the channel list, each job thread row takes a 44px tap.
    const tabletContext = await browser.newContext({ viewport: { width: 900, height: 900 }, hasTouch: true, isMobile: true, serviceWorkers: "block", timezoneId: "UTC" });
    const tablet = await tabletContext.newPage();
    tablet.on("pageerror", e => errors.push(e.message));
    tablet.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${tablet.url()}: ${message.text()}`);
    });
    await tablet.goto(origin);
    assert.ok(await tablet.evaluate(() => matchMedia("(pointer: coarse)").matches), "the tablet did not report a coarse pointer");
    const tabletRows = tablet.getByRole("group", { name: "Job threads", exact: true });
    await tabletRows.locator(`a[href="/threads/${job.id}"]`).waitFor();
    for (const row of await tabletRows.locator(".hb-thread-row").all()) await assertTapArea(`The job thread row "${await row.locator(".hb-thread-title").textContent()}"`, row);
    await tabletContext.close();
  }

  // Inbox and Team, on work this block asks for itself (a report from Pip, its revision and a request), since earlier steps change the sample report.
  {
    const teamContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const teamPage = await teamContext.newPage();
    teamPage.on("pageerror", e => errors.push(e.message));
    teamPage.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${teamPage.url()}: ${message.text()}`);
    });
    const post = (path, body) => teamPage.evaluate(async ([path, body]) => {
      const response = await fetch(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: ${response.status} ${await response.text()}`);
      return response.json();
    }, [path, body]);
    const snapshot = () => teamPage.evaluate(() => fetch("/v1/hearth").then(response => response.json()));
    await teamPage.goto(origin + "/inbox");
    await teamPage.getByRole("heading", { name: "Inbox", exact: true, level: 1 }).waitFor();
    const asPip = { bot: "pip", team: "hollow", context: "" };
    const report = await post("/v1/hearth/jobs", { ...asPip, request: "inbox-reading", title: "Inbox reading check", outcome: "Summarise the reading pane", formats: ["pdf", "csv"] });
    const reportVersions = () => snapshot().then(s => s.artifacts?.find(a => a.id === report.id)?.versions.length ?? 0);
    await expect.poll(reportVersions, { timeout: 30_000, message: "Pip's report was not delivered" }).toBe(1);
    // A revision comes back as two ## headings, which the reading pane numbers.
    await post(`/v1/hearth/artifacts/${encodeURIComponent(report.id)}`, { action: "revise", version: 1, expected: 0, text: "Number the findings" });
    await expect.poll(reportVersions, { timeout: 30_000, message: "Pip's revision was not delivered" }).toBe(2);
    const deliveries = (await snapshot()).deliveries.filter(d => d.artifact === report.id).sort((a, b) => a.version - b.version);
    assert.deepEqual(deliveries.map(d => d.version), [1, 2]);
    const latest = deliveries[1].id;
    const request = await post("/v1/hearth/jobs", { ...asPip, request: "inbox-request", title: "Inbox notebook check", outcome: "Check the inbox source [sample approval]", formats: [] });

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

    // Team: Pip's card carries the same request, answered in one click as the sample allows.
    await teamPage.getByRole("navigation", { name: "Sections", exact: true }).getByRole("link", { name: "Team", exact: true }).click();
    await teamPage.getByRole("heading", { name: "Your team", level: 1, exact: true }).waitFor();
    const pipCard = teamPage.getByRole("article", { name: "Pip", exact: true });
    await pipCard.getByText("Pip wants to open Sample notebook", { exact: true }).waitFor();
    // The work block names the job by the server's lasting number, then its title.
    assert.ok(Number.isInteger(request.number) && request.number > 0, `the server gave the job no number: ${request.number}`);
    await expect(pipCard.locator(".hb-team-title")).toHaveText(`HOB-${request.number}Inbox notebook check`);
    await expect(pipCard.locator(".hb-team-title .hb-team-number")).toHaveText(`HOB-${request.number}`);
    await pipCard.getByText(/^Paused /).waitFor();
    await pipCard.getByText("Needs you", { exact: true }).waitFor();
    await expect(pipCard.getByRole("link", { name: "Message Pip", exact: true })).toHaveAttribute("href", "/bots/pip");
    await expect(pipCard.getByRole("button", { name: "Ask why", exact: true })).toBeVisible();
    await assertHobAccessibility(teamPage);
    // The Activity timeline runs newest first: the request, then the revision's delivery above the first version's.
    const activity = teamPage.getByRole("complementary", { name: "Activity", exact: true });
    const delivered = activity.getByRole("listitem").filter({ has: teamPage.getByRole("link", { name: "Inbox reading check", exact: true }) });
    await expect(delivered).toHaveCount(2);
    assert.deepEqual(await delivered.getByRole("link").evaluateAll(links => links.map(link => link.getAttribute("href"))),
      deliveries.toReversed().map(d => `/inbox/${encodeURIComponent(d.id)}`), "the revision is not listed above the first version");
    for (const row of await delivered.all()) {
      await expect(row.getByText("Delivered", { exact: true })).toBeVisible();
      await expect(row.locator("time")).toHaveAttribute("datetime", /^\d{4}-\d{2}-\d{2}T/);
    }
    const asked = activity.getByRole("listitem").filter({ hasText: "Pip paused Inbox notebook check until you decide" });
    await asked.getByText("Needs you", { exact: true }).waitFor();
    const times = await activity.locator("time").evaluateAll(els => els.map(el => Date.parse(el.getAttribute("datetime"))));
    assert.ok(times.length >= 3, "the activity is missing rows");
    assert.deepEqual(times, times.toSorted((a, b) => b - a), "the activity is not newest first");
    await pipCard.getByRole("button", { name: "Approve once", exact: true }).click();
    await expect(pipCard.getByText("Pip wants to open Sample notebook", { exact: true })).toHaveCount(0);
    await expect(asked).toHaveCount(0);
    // The sample worker delivers an approved job on its next heartbeat, which clears its task, so either state proves the approval.
    const approved = (await snapshot()).jobs.find(j => j.id === request.id);
    assert.ok(approved.state === "working" ? approved.task === "sample-approved" : approved.state === "delivered", `the approved job is ${approved.state} with task ${approved.task}`);
    await delivered.first().getByRole("link").click();
    await teamPage.waitForURL(origin + "/inbox/" + encodeURIComponent(latest));
    await teamContext.close();
  }

  // Work started in chat: while the lead's own turn runs, its thread offers no Stop, names who is busy, and Team opens the thread.
  {
    const workContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const workPage = await workContext.newPage();
    workPage.on("pageerror", e => errors.push(e.message));
    workPage.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${workPage.url()}: ${message.text()}`);
    });
    const stops = [];
    let exampleTurn;
    workPage.on("request", request => {
      const path = new URL(request.url()).pathname;
      if (request.method() === "DELETE" && path.startsWith("/v1/chat-turns")) stops.push(path);
      if (request.method() === "POST" && path === "/v1/chat-turns") exampleTurn ??= request.postDataJSON().id;
    });
    // Until the checks are done, responses read as if the example were still running, so the lead's turn stays busy throughout; nothing is held.
    let released = false;
    const running = url => url.pathname === "/v1/activity" || /^\/v1\/chat-turns(\/[^/]+)?$/.test(url.pathname);
    await workContext.route(running, async route => {
      if (route.request().method() !== "GET") return route.fallback();
      const response = await route.fetch();
      const body = await response.json().catch(() => undefined);
      if (body === undefined || released || !exampleTurn) return body === undefined ? route.fulfill({ response }) : route.fulfill({ response, json: body });
      const turn = body.turn ?? body;
      if (turn?.id === exampleTurn && turn.state !== "running") Object.assign(turn, { state: "running", event: undefined, data: {} });
      for (const item of body.items ?? []) if (item.origin_turn_id === exampleTurn && item.status === "done") { item.status = "claimed"; delete item.completed_at; }
      await route.fulfill({ response, json: body });
    });
    await workPage.goto(origin);
    await workPage.getByRole("textbox", { name: "Message", exact: true }).fill(await workPage.evaluate(() => fetch("/v1/hearth").then(response => response.json()).then(snapshot => snapshot.chatExample)));
    await workPage.getByRole("main").getByRole("button", { name: "Send", exact: true }).click();
    await expect.poll(() => exampleTurn, { message: "the example was not sent" }).toBeTruthy();
    // Earlier blocks leave more open jobs than the channel list holds, so the thread is reached through All jobs, without reloading the chat.
    await workPage.getByRole("group", { name: "Job threads", exact: true }).getByRole("link", { name: "All jobs", exact: true }).click();
    await workPage.getByRole("heading", { name: "All jobs", level: 1, exact: true }).waitFor();
    const workRow = workPage.getByRole("main").getByRole("region", { name: "Open", exact: true }).locator(`a[href="/threads/${exampleTurn}"]`);
    await workRow.waitFor({ timeout: 30_000 });
    // Work started in chat isn't a Hearth job, so it has no number: the row and header carry the title alone.
    await expect(workRow.locator(".hb-thread-number")).toHaveCount(0);
    await workRow.click();
    await workPage.waitForURL(`${origin}/threads/${exampleTurn}`);
    const workMain = workPage.getByRole("main");
    await workMain.getByRole("textbox", { name: "Message Bracken about this job", exact: true }).waitFor();
    await expect(workMain.locator(".room-head .hb-thread-id")).toHaveCount(0);
    await expect(workMain.locator(".composer-hint")).toHaveText("Bracken is busy. You can reply when it finishes.");
    await expect(workMain.getByRole("button", { name: "Send", exact: true })).toBeDisabled();
    await expect(workMain.getByRole("button", { name: "Stop response", exact: true })).toHaveCount(0);
    await assertHobAccessibility(workPage);
    // A phone hides the composer's hint, so the line above the box says who is busy.
    await workPage.setViewportSize({ width: 390, height: 844 });
    await expect(workMain.locator(".hb-thread-busy")).toBeVisible();
    await expect(workMain.locator(".hb-thread-route")).toBeHidden();
    await expect(workMain.getByRole("button", { name: "Stop response", exact: true })).toHaveCount(0);
    await workPage.setViewportSize({ width: 1440, height: 950 });
    // Team: a hob working on a step the lead handed out opens this thread rather than the chat.
    await workPage.getByRole("navigation", { name: "Sections", exact: true }).getByRole("link", { name: "Team", exact: true }).click();
    await workPage.getByRole("heading", { name: "Your team", level: 1, exact: true }).waitFor();
    const handedCards = workPage.locator(".hb-team-card.working").filter({ has: workPage.getByRole("heading", { name: /^(Fern|Pip)$/ }) });
    await expect.poll(() => handedCards.getByRole("link", { name: "Open job thread", exact: true }).evaluateAll(links => links.map(link => link.getAttribute("href"))), { message: "no working hob's card opened the chat work's thread", timeout: 15_000 })
      .toContain(`/threads/${exampleTurn}`);
    await expect(handedCards.getByRole("link", { name: /^Watch (Fern|Pip) work$/ })).toHaveCount(0);
    assert.deepEqual(stops, [], "the chat work's thread stopped the lead's turn");
    released = true;
    await workContext.unrouteAll({ behavior: "ignoreErrors" });
    await workContext.close();
  }

  // The Board: jobs in three counted columns with time and hob filters, every card reachable by keyboard, and a ⌘J chat dock that opens a card's thread and replies in it.
  {
    const boardContext = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC" });
    const boardPage = await boardContext.newPage();
    boardPage.on("pageerror", e => errors.push(e.message));
    boardPage.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${boardPage.url()}: ${message.text()}`);
    });
    const turns = [], decided = [];
    boardPage.on("request", request => {
      const path = new URL(request.url()).pathname;
      if (request.method() === "POST" && path === "/v1/chat-turns") turns.push(request.postDataJSON());
      if (request.method() === "POST" && /^\/v1\/hearth\/jobs\/[^/]+$/.test(path)) decided.push(path);
    });
    const snapshot = () => boardPage.evaluate(() => fetch("/v1/hearth").then(response => response.json()));
    await boardPage.goto(origin + "/board");
    const main = boardPage.getByRole("main");
    await main.getByRole("heading", { name: "Board", level: 1, exact: true }).waitFor();
    const sections = boardPage.getByRole("navigation", { name: "Sections", exact: true });
    await expect(sections.getByRole("link", { name: "Board", exact: true })).toHaveAttribute("aria-current", "page");
    assert.equal(await boardPage.locator(".hb-channels").count(), 0, "the Board shows the channel list");
    const job = await boardPage.evaluate(() => fetch("/v1/hearth/jobs", { method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ request: "board-sample", title: "Board notebook check", outcome: "Check the board source [sample approval]", bot: "fern", team: "hollow", context: "", formats: [] }) }).then(r => r.ok ? r.json() : undefined));
    assert.ok(job?.id, "could not give Fern a job");
    const column = name => main.locator(".hb-board-column").filter({ has: boardPage.getByRole("heading", { name: new RegExp(`^${name}, \\d+$`), level: 2 }) });
    const card = column("Needs you").getByRole("article", { name: "Board notebook check", exact: true });
    await card.waitFor({ timeout: 30_000 });
    const number = (await snapshot()).jobs.find(j => j.id === job.id).number;
    assert.ok(number > 0, "the job has no server number");
    await expect(card.locator(".hb-board-id")).toHaveText(`HOB-${number}`);
    await expect(card.getByText("Permission", { exact: true })).toBeVisible();
    await expect(card.getByText("Fern wants to open Sample notebook.", { exact: true })).toBeVisible();
    // Each column's count is its number of cards, and an empty column says so.
    for (const name of ["Needs you", "In progress", "Finished"]) {
      const cards = await column(name).getByRole("article").count();
      await expect(column(name).getByRole("heading", { level: 2 }), `the ${name} count is not its card count`).toHaveAccessibleName(`${name}, ${cards}`);
      await expect(column(name).locator(".hb-board-count")).toHaveText(String(cards));
      if (!cards) await column(name).locator(".hb-board-empty").waitFor();
    }
    // Keyboard: Tab from New job reaches every card in reading order.
    const cardIds = await main.locator(".hb-board-title button").evaluateAll(buttons => buttons.map(button => button.dataset.thread));
    assert.ok(cardIds.includes(job.id));
    await main.getByRole("button", { name: "New job", exact: true }).focus();
    const reached = [];
    for (const _ of cardIds) {
      await boardPage.keyboard.press("Tab");
      reached.push(await boardPage.evaluate(() => document.activeElement?.dataset.thread));
    }
    assert.deepEqual(reached, cardIds, "Tab did not reach every card");
    // Enter on the card opens its thread in the dock, with focus in the composer and the card marked open.
    const open = card.getByRole("button", { name: "Board notebook check", exact: true });
    await open.focus();
    await boardPage.keyboard.press("Enter");
    await boardPage.waitForURL(`${origin}/board?job=${encodeURIComponent(job.id)}`);
    const dock = boardPage.getByRole("complementary", { name: "Chat", exact: true });
    const toggle = boardPage.locator(".hb-header").getByRole("button", { name: /^Chat/ });
    await expect(toggle).toHaveAttribute("aria-pressed", "true");
    await expect(toggle).toHaveAttribute("aria-keyshortcuts", "Meta+J Control+J");
    const box = dock.getByRole("textbox", { name: "Message Fern about this job", exact: true });
    await expect(box).toBeFocused();
    await expect(open).toHaveAttribute("aria-current", "true");
    await expect(card.getByText("Discussing in chat", { exact: true })).toBeVisible();
    await expect(dock.locator(".hb-dock-head .hb-thread-id")).toHaveText(`HOB-${number}`);
    await expect(dock.getByRole("link", { name: "Open job", exact: true })).toHaveAttribute("href", `/threads/${job.id}`);
    await dock.getByRole("region", { name: "Fern wants to open Sample notebook", exact: true }).waitFor();
    await expect(dock.locator(".thread-in .msg.me").first()).toContainText("Check the board source");
    // The dock sits beside the columns at its 400px width rather than over them.
    const [boardBox, dockBox] = [await main.locator(".hb-board").boundingBox(), await dock.boundingBox()];
    assert.ok(Math.abs(dockBox.width - 400) <= 1 && boardBox.x + boardBox.width <= dockBox.x + 0.5, `the dock is ${dockBox.width}px wide at ${dockBox.x}, the Board ends at ${boardBox.x + boardBox.width}`);
    // A reply goes to Fern with the job attached and Fern's answer lands in the dock; nothing is decided.
    await box.fill("Which notebook pages?");
    await dock.getByRole("button", { name: "Send", exact: true }).click();
    await expect.poll(() => turns.length, { message: "the reply was not sent" }).toBe(1);
    assert.deepEqual([turns[0].bot, turns[0].message, turns[0].job], ["fern", "Which notebook pages?", job.id]);
    // The scripted answer depends on Fern's earlier talk, so the check is that an answer follows the message.
    await expect.poll(() => dock.locator(".thread-in .col > *").evaluateAll(entries => entries.slice(-2).map(entry => entry.matches(".msg.me") ? `me:${entry.querySelector(".txt")?.textContent}` : entry.matches(".msg:not(.hb-request)") && !entry.hasAttribute("aria-busy") ? "hob" : "other")),
      { timeout: 30_000, message: "Fern's answer did not follow the reply in the dock" }).toEqual(["me:Which notebook pages?", "hob"]);
    await dock.locator(".composer-hint").filter({ hasText: /^Enter to send/ }).waitFor({ timeout: 30_000 });
    await assertHobAccessibility(boardPage);
    // ⌘J closes the dock and returns focus to the card; ⌘J opens it again on the same card; Escape closes it.
    await box.focus();
    await boardPage.keyboard.press("Control+j");
    await dock.waitFor({ state: "detached" });
    await expect(open).toBeFocused();
    await expect(toggle).toHaveAttribute("aria-pressed", "false");
    await boardPage.keyboard.press("Control+j");
    await expect(box).toBeFocused();
    await boardPage.keyboard.press("Escape");
    await dock.waitFor({ state: "detached" });
    await expect(open).toBeFocused();
    // The header toggle and the dock's Close do the same.
    await toggle.click();
    await dock.getByRole("button", { name: "Close chat", exact: true }).click();
    await dock.waitFor({ state: "detached" });
    await expect(open).toBeFocused();
    // The time filter is a menu worked by keyboard; All keeps the card, and the hob filter hides another hob's work.
    const time = main.getByRole("button", { name: "Time: This week", exact: true });
    await expect(time).toHaveAttribute("aria-haspopup", "menu");
    await time.focus();
    await boardPage.keyboard.press("Enter");
    const timeMenu = main.getByRole("menu", { name: "Time", exact: true });
    await expect(timeMenu.getByRole("menuitemradio", { name: "This week", exact: true })).toBeFocused();
    await boardPage.keyboard.press("ArrowDown");
    await expect(timeMenu.getByRole("menuitemradio", { name: "All", exact: true })).toBeFocused();
    await boardPage.keyboard.press("Enter");
    await timeMenu.waitFor({ state: "detached" });
    await expect(main.getByRole("button", { name: "Time: All", exact: true })).toBeFocused();
    await card.waitFor();
    await main.getByRole("button", { name: "Hob: All hobs", exact: true }).click();
    await main.getByRole("menu", { name: "Hob", exact: true }).getByRole("menuitemradio", { name: "Pip", exact: true }).click();
    await expect(card).toHaveCount(0);
    await main.getByRole("button", { name: "Hob: Pip", exact: true }).click();
    await main.getByRole("menu", { name: "Hob", exact: true }).getByRole("menuitemradio", { name: "All hobs", exact: true }).click();
    await card.waitFor();
    assert.deepEqual(decided, [], "the Board decided a request");
    // The header keeps the toggle and every tab inside it from the narrowest desktop up, with the dock open.
    await toggle.click();
    for (const width of [661, 900, 1180, 1440]) {
      await boardPage.setViewportSize({ width, height: 900 });
      const { problems } = await shellFit(boardPage);
      assert.deepEqual(problems, [], `the Board overflowed at ${width}px with the dock open`);
      const toggleBox = await toggle.boundingBox(), header = await boardPage.locator(".hb-header").boundingBox();
      assert.ok(toggleBox && toggleBox.x + toggleBox.width <= header.x + header.width, `the dock toggle spills out of the header at ${width}px`);
    }
    await boardContext.close();
  }

  // Phone at 390×844: the header, chips, banner and bottom bar reach every section, the command bar and a job thread, each with a 44px tap, and desktop keeps none of it.
  {
    const phoneContext = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, serviceWorkers: "block", timezoneId: "UTC" });
    const phoneTask = { id: "phone-task", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: new Date().toISOString(),
      operation: { action: "tool:web_fetch", resource: "https://example.com/rates", summary: "Open the rates page", grantable: true, labels: ["network"] } };
    const decided = [];
    await phoneContext.route("**/v1/task-approvals?**", route => route.fulfill({ json: { records: [phoneTask] } }));
    await phoneContext.route(url => url.pathname === "/v1/task-approvals/phone-task", route => route.fulfill({ json: { record: phoneTask } }));
    await phoneContext.route("**/v1/task-approvals/phone-task/decide", route => { decided.push(route.request().url()); return route.fulfill({ status: 409, json: { error: "not here" } }); });
    // The sample's waiting job names the real task routed above, so its Review goes to the drawer rather than the one-click sample buttons.
    await phoneContext.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch();
      const body = await response.json();
      for (const j of body.jobs ?? []) if (j.state === "waiting") j.task = phoneTask.id;
      await route.fulfill({ response, json: body });
    });
    const phonePage = await phoneContext.newPage();
    phonePage.on("pageerror", e => errors.push(e.message));
    phonePage.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${phonePage.url()}: ${message.text()}`);
    });
    await phonePage.goto(origin);
    await phonePage.getByRole("textbox", { name: "Message", exact: true }).waitFor();
    assert.ok(await phonePage.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "the phone chat scrolls sideways");
    const top = phonePage.locator(".hb-top");
    // Chat and Board live in the bottom bar only, and the room's buttons share the top row, so the chat starts under 160px.
    assert.equal(await top.getByRole("group", { name: "View" }).count(), 0, "the phone header still has a Chat/Board switch");
    const today = top.getByRole("button", { name: "Today", exact: true });
    await expect(today).toBeVisible();
    assert.ok((await phonePage.locator(".thread").boundingBox()).y < 160, "the phone header is 160px or taller");
    await expect(phonePage.getByRole("heading", { name: "Bracken", level: 1 })).toHaveCount(1);
    const chips = top.getByRole("navigation", { name: "Hobs and jobs", exact: true });
    const bracken = chips.getByRole("link", { name: /^Bracken, / });
    await expect(bracken).toHaveAttribute("aria-current", "page");
    const jobChip = chips.getByRole("link", { name: /^HOB-\d+, .+, needs you, 1 request$/ }).first();
    await jobChip.waitFor({ timeout: 30_000 });
    const sections = phonePage.getByRole("navigation", { name: "Sections", exact: true });
    for (const [name, target] of [["Today", today],
      ["the Bracken chip", bracken], ["the job chip", jobChip], ["the wordmark", top.getByRole("link", { name: "Hob home", exact: true })],
      ...["Chat", "Board", "Inbox", "Schedules"].map(tab => [`the ${tab} tab`, sections.getByRole("link", { name: tab, exact: true })]), ["More", sections.getByRole("button", { name: "More", exact: true })]]) {
      await assertTapArea(name, target);
    }
    // One line says what waits on you; Review opens the review drawer for a real request, and decides nothing.
    const banner = phonePage.getByRole("main").locator(".hb-phone-banner");
    await expect(banner).toContainText(/^HOB-\d+ · Fern needs permission/);
    await expect(banner).toContainText(/Review$/);
    await assertTapArea("the needs-you banner", banner);
    assert.equal(await banner.evaluate(el => getComputedStyle(el.querySelector(".hb-phone-banner-text")).whiteSpace), "nowrap", "the banner wraps");
    await expect(phonePage.locator(".hb-room .hb-decision-pill")).toBeHidden();
    await banner.click();
    const phoneDrawer = phonePage.getByRole("dialog", { name: "Fern needs your approval", exact: true });
    await phoneDrawer.getByText("tool:web_fetch https://example.com/rates", { exact: true }).waitFor();
    await phonePage.keyboard.press("Escape");
    await phoneDrawer.waitFor({ state: "detached" });
    assert.ok(await banner.evaluate(el => el === document.activeElement), "closing the drawer did not return to the banner");
    assert.deepEqual(decided, [], "the banner decided a request");
    await assertHobAccessibility(phonePage);
    // A job chip opens its thread, whose header keeps Work record on the title's row.
    const number = (await jobChip.locator(".hb-chip-number").textContent()).trim();
    await jobChip.click();
    await phonePage.waitForURL(/\/threads\/[^/]+$/);
    await expect(jobChip).toHaveAttribute("aria-current", "page");
    await expect(phonePage.getByRole("main").locator(".room-head .hb-thread-id")).toHaveText(number);
    await expect(sections.getByRole("link", { name: "Chat", exact: true })).toHaveAttribute("aria-current", "page");
    const workRecord = phonePage.getByRole("main").getByRole("link", { name: "Work record", exact: true });
    const [recordBox, titleBox] = [await workRecord.boundingBox(), await phonePage.getByRole("main").locator(".room-head h1").boundingBox()];
    assert.ok(recordBox.y < titleBox.y + titleBox.height && recordBox.y + recordBox.height > titleBox.y, "Work record wrapped below the thread title");
    assert.ok(recordBox.x + recordBox.width <= 390, "Work record overflowed the phone");
    await assertTapArea("Work record", workRecord);
    // The bottom bar reaches Inbox and Schedules; More reaches Team, Files, All jobs, Settings and Search.
    for (const [tab, path, heading] of [["Inbox", "/inbox", "Inbox"], ["Schedules", "/schedules", "A rhythm for your Hobs."]]) {
      await sections.getByRole("link", { name: tab, exact: true }).click();
      await phonePage.waitForURL(origin + path);
      await phonePage.getByRole("heading", { name: heading, level: 1, exact: true }).waitFor();
      await expect(sections.getByRole("link", { name: tab, exact: true })).toHaveAttribute("aria-current", "page");
    }
    const more = sections.getByRole("button", { name: "More", exact: true });
    const sheet = phonePage.getByRole("dialog", { name: "More", exact: true });
    for (const [name, path, heading] of [["Team", "/hobs", "Your team"], ["Files", "/artifacts", "Files"], ["All jobs", "/threads", "All jobs"], ["Settings", "/settings/delivery", "Settings"]]) {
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
    // The Board tab opens the Board view, once it is mounted.
    await sections.getByRole("link", { name: "Board", exact: true }).click();
    await phonePage.waitForURL(origin + "/board");
    await expect(sections.getByRole("link", { name: "Board", exact: true })).toHaveAttribute("aria-current", "page");
    const boardHeading = phonePage.getByRole("main").getByRole("heading", { level: 1 }).first();
    await boardHeading.waitFor();
    await expect(boardHeading).toHaveText("Board");
    const board = phonePage.getByRole("main");
    for (const [name, target] of [["The Board's Time", board.getByRole("button", { name: /^Time: / })], ["The Board's Hob", board.getByRole("button", { name: /^Hob: / })], ["The Board's New job", board.getByRole("button", { name: "New job", exact: true })]]) {
      await assertTapArea(name, target);
    }
    // Phone columns stack full width, and every card and its ID fit on one line inside its column.
    const boardFit = await board.evaluate(main => {
      const columns = [...main.querySelectorAll(".hb-board-column")];
      const boxes = columns.map(column => column.getBoundingClientRect());
      const problems = [];
      boxes.forEach((box, index) => {
        if (index > 0 && box.top < boxes[index - 1].bottom) problems.push(`column ${index + 1} sits beside the one above`);
        if (box.width < innerWidth - 40) problems.push(`column ${index + 1} is ${Math.round(box.width)}px wide`);
      });
      for (const [index, column] of columns.entries()) for (const card of column.querySelectorAll(".hb-board-card")) {
        const box = card.getBoundingClientRect();
        if (box.left < boxes[index].left - 0.5 || box.right > boxes[index].right + 0.5) problems.push(`a card spills out of column ${index + 1}`);
      }
      for (const id of main.querySelectorAll(".hb-board-id")) if (id.getBoundingClientRect().height > parseFloat(getComputedStyle(id).fontSize) * 1.6) problems.push(`"${id.textContent}" wraps`);
      return { columns: columns.length, ids: main.querySelectorAll(".hb-board-id").length, problems };
    });
    assert.deepEqual(boardFit, { columns: 3, ids: boardFit.ids, problems: [] }, "the phone Board does not fit");
    assert.ok(boardFit.ids > 0, "the phone Board showed no job IDs to measure");
    await sections.getByRole("link", { name: "Chat", exact: true }).click();
    await phonePage.waitForURL(origin + "/");
    await sections.getByRole("link", { name: "Board", exact: true }).click();
    await phonePage.waitForURL(origin + "/board");
    // Desktop keeps its header and channel list, with none of the phone's controls.
    await phonePage.setViewportSize({ width: 1440, height: 900 });
    await phonePage.goto(origin);
    await phonePage.locator(".hb-header").waitFor();
    for (const selector of [".hb-top", ".hb-chips", ".hb-tabbar", ".hb-phone-banner", ".hb-top-actions"]) {
      assert.equal(await phonePage.locator(selector).count(), 0, `desktop shows the phone's ${selector}`);
    }
    await phonePage.getByRole("navigation", { name: "Conversations", exact: true }).waitFor();
    await phoneContext.close();
  }
  assert.deepEqual(errors, []);
  assert.deepEqual(cspViolations, []);

  // Chat beside a page. Late answers leave view and focus alone.
  {
    const chatPage = await browser.newPage({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC" });
    chatPage.setDefaultTimeout(18000);
    const chatErrors = [];
    chatPage.on("pageerror", e => chatErrors.push(e.message));
    const panel = chatPage.getByRole("complementary", { name: "Chat", exact: true });
    const box = panel.getByRole("textbox", { name: "Message" });
    const hobName = panel.locator(".hb-chat-panel-name h2");
    const search = chatPage.getByRole("searchbox", { name: "Search files" });
    const sections = chatPage.getByRole("navigation", { name: "Sections" });
    // Holds the next post to a path until released.
    const hold = async path => {
      let release, seen, taken = false;
      const gate = new Promise(done => release = done), arrived = new Promise(done => seen = done);
      await chatPage.route(url => url.pathname === path, async route => {
        if (taken || route.request().method() !== "POST") return route.fallback();
        taken = true;
        seen();
        await gate;
        await route.fallback();
      });
      return { arrived, release };
    };

    await chatPage.goto(origin + "/artifacts");
    await panel.waitFor();
    assert.equal(await chatPage.locator("h1").count(), 1, "the panel added a second page heading");
    await box.fill("half written");
    await chatPage.locator('a[href^="/artifacts/support-report"]').first().click();
    await chatPage.getByRole("heading", { level: 1, name: "What people keep asking us" }).waitFor();
    await expect(hobName).toHaveText("Pip");
    await sections.getByRole("link", { name: "Files", exact: true }).click();
    await expect(hobName).toHaveText("Bracken");
    await expect(box).toHaveValue("half written");

    // Close, reload, reopen and the keys.
    await panel.getByRole("button", { name: "Close chat", exact: true }).click();
    const opener = chatPage.getByRole("button", { name: "Chat with Bracken", exact: true });
    await expect(opener).toBeFocused();
    await chatPage.reload();
    await opener.waitFor();
    assert.equal(await panel.count(), 0, "a closed panel came back after a reload");
    await chatPage.keyboard.press("Control+j");
    await expect(box).toBeFocused();
    await chatPage.keyboard.press("Control+j");
    await expect(opener).toBeFocused();
    await opener.click();
    await expect(box).toBeFocused();

    // Widen and back.
    await box.fill("still here");
    await panel.getByRole("button", { name: "Widen chat", exact: true }).click();
    await chatPage.waitForURL(origin + "/");
    const fullBox = chatPage.getByRole("textbox", { name: "Message" });
    await expect(fullBox).toHaveValue("still here");
    await expect(fullBox).toBeFocused();
    await chatPage.getByRole("button", { name: "Put chat back beside the page", exact: true }).click();
    await chatPage.waitForURL(origin + "/artifacts");
    await expect(panel.getByRole("button", { name: "Widen chat", exact: true })).toBeFocused();
    await expect(box).toHaveValue("still here");

    // A reply that finishes after the page changed shows once.
    const sent = "What time is it, from beside the page?";
    const turn = await hold("/v1/chat-turns");
    await box.fill(sent);
    await panel.getByRole("button", { name: "Send", exact: true }).click();
    await turn.arrived;
    await chatPage.locator('a[href^="/artifacts/support-report"]').first().click();
    await sections.getByRole("link", { name: "Files", exact: true }).click();
    await search.click();
    await chatPage.keyboard.type("abc");
    turn.release();
    await expect(panel.locator(".msg.me").filter({ hasText: sent })).toHaveCount(1);
    await expect(panel.getByRole("button", { name: "Send", exact: true })).toBeVisible({ timeout: 30000 });
    await expect(search).toBeFocused();
    await expect(box).toHaveValue("");

    // Each changes the screen while the send is held.
    for (const [name, change] of [
      ["another hob", () => panel.getByRole("button", { name: "Chat with Fern", exact: true }).click()],
      ["a closed panel", () => panel.getByRole("button", { name: "Close chat", exact: true }).click()],
    ]) {
      if (!await panel.count()) await chatPage.keyboard.press("Control+j");
      if (await hobName.textContent() !== "Bracken") await panel.getByRole("button", { name: "Chat with Bracken", exact: true }).click();
      const held = await hold("/v1/chat-turns");
      await box.fill(`Held for ${name}`);
      await panel.getByRole("button", { name: "Send", exact: true }).click();
      await held.arrived;
      await change();
      await search.fill("");
      await search.click();
      const shown = await panel.count() ? await hobName.textContent() : "closed";
      held.release();
      await chatPage.waitForTimeout(2500);
      assert.equal(await panel.count() ? await hobName.textContent() : "closed", shown, `a late reply changed ${name}`);
      await expect(search).toBeFocused();
    }

    // A question answered late takes neither the view nor focus.
    await chatPage.keyboard.press("Control+j");
    const question = { id: "chat-held", created_at: new Date().toISOString(), updated_at: new Date().toISOString(), state: "waiting", event: "needs_confirmation", message: "Read it", data: { promptId: "held-prompt", reason: "Read the notebook?" } };
    const asksBracken = url => url.pathname === "/v1/chat-turns" && url.searchParams.get("bot") === "bracken";
    await chatPage.route(asksBracken, route => route.fulfill({ json: { turn: question } }));
    await chatPage.route(url => url.pathname === "/v1/chat-turns/chat-held", route => route.fulfill({ json: question }));
    let answer;
    const answered = new Promise(done => answer = done);
    await chatPage.route(url => url.pathname.startsWith("/v1/prompts/"), async route => { await answered; await route.fulfill({ json: {} }); });
    await chatPage.reload();
    const approve = panel.getByRole("button", { name: "Approve: Read the notebook?" });
    await approve.waitFor();
    assert.equal(await approve.evaluate(el => el === document.activeElement), false, "a question beside the page pulled focus");
    await approve.click();
    await panel.getByRole("button", { name: "Chat with Fern", exact: true }).click();
    await search.click();
    answer();
    await chatPage.waitForTimeout(1000);
    await expect(search).toBeFocused();
    await expect(hobName).toHaveText("Fern");

    // Narrower than the panel needs, the button goes to the full chat.
    await chatPage.setViewportSize({ width: 1024, height: 800 });
    await expect(panel).toHaveCount(0);
    await chatPage.getByRole("link", { name: "Chat with Fern", exact: true }).click();
    await chatPage.waitForURL(origin + "/bots/fern");
    assert.equal(await chatPage.getByRole("button", { name: "Put chat back beside the page" }).count(), 0);
    assert.deepEqual(chatErrors, []);
    await chatPage.close();
  }
  // The panel follows the page's hob, and closing, widening or switching keeps the reader's place.
  {
    const besideContext = await browser.newContext({ viewport: { width: 1280, height: 700 }, serviceWorkers: "block" });
    const besidePage = await besideContext.newPage();
    besidePage.on("pageerror", e => errors.push(e.message));
    const text = Array.from({ length: 40 }, (_, i) => `Paragraph ${i + 1} of the brief.${[20, 22].includes(i) ? "\n\nDone." : ""}`).join("\n\n"), date = new Date().toISOString();
    const brief = { id: "long-brief", title: "Long brief", bot: "bracken", team: "hollow", approved: 0, versions: [{ number: 1, base: 0, text, date, job: "", files: [] }] };
    const entry = { id: "long-brief-1", kind: "result", title: "Long brief", text: "", artifact: "long-brief", version: 1, bot: "bracken", team: "hollow", date, read: true, archived: false };
    await besideContext.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch(), body = await response.json();
      await route.fulfill({ response, json: { ...body, artifacts: [...body.artifacts, brief], deliveries: [...body.deliveries, entry] } });
    });
    // An earlier job sits above the brief, and can be made to load late.
    const early = new Date(Date.now() - 3600_000).toISOString();
    const earlier = { id: "earlier-job", recipient: "bracken", sender: "operator", kind: "task", status: "done", priority: 0, attempts: 1, subject: "An earlier job", result: "One.\n\nTwo.\n\nThree.", created_at: early, completed_at: early };
    let loads = Promise.resolve();
    await besideContext.route(url => url.pathname === "/v1/bots/bracken/inbox", async route => {
      const response = await route.fetch(), body = await response.json();
      await loads;
      await route.fulfill({ response, json: { ...body, items: [...body.items ?? [], earlier] } });
    });
    let extra = 0;
    await besideContext.route(url => url.pathname === "/v1/bots", async route => {
      const response = await route.fetch(), body = await response.json();
      const more = bots => [...bots, ...Array.from({ length: extra }, (_, i) => ({ ...bots.find(bot => bot.id === "fern"), id: `extra-${i}`, display_name: `Extra ${i}` }))];
      await route.fulfill({ response, json: Array.isArray(body) ? more(body) : { ...body, bots: more(body.bots) } });
    });
    const panel = besidePage.getByRole("complementary", { name: "Chat", exact: true });
    const main = besidePage.getByRole("main"), hobName = panel.getByRole("heading", { level: 2 }).first();
    const inPanel = name => panel.getByRole("button", { name, exact: true });
    const place = (root, words) => root.getByText(words, { exact: true }).evaluate(el => Math.round(el.getBoundingClientRect().top));
    const near = (words, before, why) => expect.poll(async () => Math.abs(await place(main, words) - before) <= 3, why).toBe(true);

    // A hob picked on Files gives way to a report's own hob, even when that is the lead.
    await besidePage.goto(origin + "/artifacts");
    await inPanel("Chat with Fern").click();
    await expect(hobName).toHaveText("Fern");
    await main.getByRole("link", { name: /Long brief/ }).click();
    await expect(hobName).toHaveText("Bracken");

    // Closing leaves the report where it was.
    await main.getByText("Paragraph 30 of the brief.", { exact: true }).scrollIntoViewIfNeeded();
    const reading = await place(main, "Paragraph 30 of the brief.");
    await inPanel("Close chat").click();
    await expect(besidePage.getByRole("button", { name: "Chat with Bracken", exact: true })).toBeFocused();
    await near("Paragraph 30 of the brief.", reading, "closing the chat moved the report");
    await besidePage.keyboard.press("Control+j");

    // The chat comes back where it was read to.
    const line = "Paragraph 12 of the brief.";
    await panel.getByText(line, { exact: true }).waitFor();
    await panel.getByText("An earlier job").first().waitFor();
    await panel.getByLabel("Conversation", { exact: true }).evaluate((pane, words) => {
      const row = [...pane.querySelectorAll("p")].find(el => el.textContent === words);
      pane.scrollTop += row.getBoundingClientRect().top - pane.getBoundingClientRect().top - 40;
    }, line);
    // Measured from the panel, as the page behind it can scroll.
    const lineTop = async () => await place(panel, line) - Math.round((await panel.boundingBox()).y);
    const read = await lineTop();
    const kept = why => expect.poll(async () => Math.abs(await lineTop() - read) <= 3, why).toBe(true);
    await besidePage.waitForTimeout(100);
    await inPanel("Close chat").click();
    await besidePage.keyboard.press("Control+j");
    await kept("reopening the chat lost its place");
    await inPanel("Chat with Pip").click();
    await inPanel("Chat with Bracken").click();
    await kept("switching hob and back lost the chat's place");
    let loaded;
    loads = new Promise(resolve => { loaded = resolve; });
    await inPanel("Chat with Pip").click();
    await inPanel("Chat with Bracken").click();
    await panel.getByText(line, { exact: true }).waitFor();
    await expect(panel.getByText("An earlier job")).toHaveCount(0);
    await kept("the chat lost its place while an earlier job loaded");
    loaded();
    await panel.getByText("An earlier job").first().waitFor();
    await kept("an earlier job moved the chat when it loaded");

    // Of two lines that say the same, it returns to the one being read.
    const done = panel.getByText("Done.", { exact: true }).first();
    const doneTop = async () => await done.evaluate(el => Math.round(el.getBoundingClientRect().top - el.closest('[aria-label="Conversation"]').getBoundingClientRect().top));
    await done.evaluate(el => {
      const pane = el.closest('[aria-label="Conversation"]');
      pane.scrollTop += el.getBoundingClientRect().top - pane.getBoundingClientRect().top - 4;
    });
    const resting = await doneTop();
    const stays = why => expect.poll(async () => Math.abs(await doneTop() - resting) <= 3, why).toBe(true);
    await besidePage.waitForTimeout(100);
    loads = new Promise(resolve => { loaded = resolve; });
    await inPanel("Chat with Pip").click();
    await inPanel("Chat with Bracken").click();
    await done.waitFor();
    await expect(panel.getByText("An earlier job")).toHaveCount(0);
    await stays("the chat went to another line that says the same");
    loaded();
    await panel.getByText("An earlier job").first().waitFor();
    await stays("the repeated line moved when an earlier job loaded");
    await done.evaluate((el, words) => {
      const pane = el.closest('[aria-label="Conversation"]'), row = [...pane.querySelectorAll("p")].find(p => p.textContent === words);
      pane.scrollTop += row.getBoundingClientRect().top - pane.getBoundingClientRect().top - 40;
    }, line);
    await kept("the test could not go back to its line");
    await besidePage.waitForTimeout(100);
    await inPanel("Widen chat").click();
    await besidePage.getByRole("button", { name: "Put chat back beside the page", exact: true }).click();
    await kept("widening and back lost the chat's place");
    await near("Paragraph 30 of the brief.", reading, "putting the chat back moved the report");

    // A report removed on the full page stays removed.
    await main.getByRole("button", { name: "Ask Bracken", exact: true }).click();
    await panel.getByText("Asking about", { exact: true }).waitFor();
    await inPanel("Widen chat").click();
    await besidePage.getByRole("button", { name: "Remove report context", exact: true }).click();
    await expect(besidePage.getByText("Asking about", { exact: true })).toHaveCount(0);
    await besidePage.goBack();
    await besidePage.waitForURL(url => url.pathname === "/artifacts/long-brief");
    await expect(hobName).toHaveText("Bracken");
    await expect(panel.getByText("Asking about", { exact: true })).toHaveCount(0);

    // Asking one hob why, then opening another's chat, leaves focus there.
    await panel.getByRole("textbox", { name: "Message", exact: true }).fill("Hello from the report");
    await inPanel("Send").click();
    await panel.locator(".msg.me").filter({ hasText: "Hello from the report" }).waitFor();
    await inPanel("Send").waitFor({ timeout: 30000 });
    await inPanel("Chat with Fern").click();
    let release;
    const held = new Promise(resolve => { release = resolve; });
    await besideContext.route(url => url.pathname === "/v1/chat-turns", async route => {
      if (route.request().method() === "POST") await held;
      await route.fallback();
    });
    await inPanel("Ask Fern why").first().click();
    await inPanel("Chat with Bracken").click();
    await besidePage.waitForTimeout(500);
    await expect(hobName, "a question for one hob took focus in another's chat").toBeFocused();
    release();
    await besidePage.waitForTimeout(500);
    await expect(hobName).toBeFocused();

    // Each hob's draft keeps its own report, wherever it is sent from.
    let posted;
    await besideContext.route(url => url.pathname === "/v1/chat-turns", async route => {
      if (route.request().method() !== "POST") return route.fallback();
      posted = route.request().postDataJSON();
      await route.fulfill({ status: 503, json: { error: "Not now." } });
    });
    const about = (root, title) => root.locator(".hb-chat-report").getByRole("link", { name: title, exact: true });
    const sends = async (root, id, version, why) => {
      posted = undefined;
      await root.getByRole("textbox", { name: "Message", exact: true }).fill("Is this finished?");
      await root.getByRole("button", { name: "Send", exact: true }).click();
      await expect.poll(() => posted?.report, why).toEqual({ id, version });
    };
    await main.getByRole("button", { name: "Ask Bracken", exact: true }).click();
    await panel.getByRole("textbox", { name: "Message", exact: true }).fill("Is this finished?");
    await besidePage.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: "Files", exact: true }).click();
    await main.getByRole("link", { name: /What people keep asking us/ }).first().click();
    await main.getByRole("button", { name: "Ask Pip", exact: true }).click();
    // Earlier steps may have revised it.
    const pipVersion = Number(await main.getByLabel("Version", { exact: true }).inputValue());
    await about(panel, "What people keep asking us").waitFor();
    await inPanel("Chat with Bracken").click();
    await about(panel, "Long brief").waitFor();
    await expect(panel.getByRole("textbox", { name: "Message", exact: true })).toHaveValue("Is this finished?");
    await sends(panel, "long-brief", 1, "asking another hob changed the first one's report");
    await besidePage.setViewportSize({ width: 1024, height: 700 });
    await besidePage.getByRole("link", { name: "Chat with Bracken", exact: true }).click();
    await besidePage.waitForURL(url => url.pathname === "/" && url.searchParams.get("report") === "long-brief" && url.searchParams.get("version") === "1");
    await about(main, "Long brief").waitFor();
    await sends(main, "long-brief", 1, "the Chat link lost the report");
    await besidePage.getByRole("navigation", { name: "Conversations" }).getByRole("link", { name: /Pip/ }).click();
    await about(main, "What people keep asking us").waitFor();
    await sends(main, "support-report", pipVersion, "opening a hob from the list lost its report");

    // An old link to a version that is gone leaves the draft's report alone.
    const follow = to => besidePage.evaluate(to => {
      history.pushState({ key: `link-${to}` }, "", to);
      dispatchEvent(new PopStateEvent("popstate", { state: history.state }));
    }, to);
    for (const gone of ["report=long-brief&version=99", "report=support-report&version=1", "report=nowhere&version=1", "report=long-brief"]) {
      await follow(`/bots/bracken?${gone}`);
      await expect(main.getByRole("textbox", { name: "Message", exact: true })).toHaveValue("Is this finished?");
      await expect(about(main, "Long brief"), `${gone} replaced the draft's report`).toBeVisible();
    }
    await besidePage.setViewportSize({ width: 1280, height: 700 });
    await besidePage.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: "Files", exact: true }).click();
    if (await inPanel("Chat with Bracken").count()) await inPanel("Chat with Bracken").click();
    await sends(panel, "long-brief", 1, "a link to a missing version took the report off the draft");

    // A link can arrive before its version does. The draft takes it once it is there.
    const refreshed = () => besidePage.waitForResponse(response => new URL(response.url()).pathname === "/v1/hearth");
    await follow("/bots/bracken?report=long-brief&version=2");
    await refreshed();
    await expect(main.locator(".hb-chat-report")).toContainText("Long brief · v1");
    brief.versions.push({ ...brief.versions[0], number: 2, base: 1 });
    await expect(main.locator(".hb-chat-report"), "a version that arrived after its link was ignored").toContainText("Long brief · v2");
    await sends(main, "long-brief", 2, "the draft kept the older version");
    await main.getByRole("button", { name: "Remove report context", exact: true }).click();
    await refreshed();
    await expect(main.locator(".hb-chat-report"), "a removed report came back").toHaveCount(0);

    // Removing the report also drops a link still waiting for its version.
    await follow("/bots/bracken?report=long-brief&version=1");
    await expect(main.locator(".hb-chat-report")).toContainText("Long brief · v1");
    await follow("/bots/bracken?report=long-brief&version=3");
    await main.getByRole("button", { name: "Remove report context", exact: true }).click();
    brief.versions.push({ ...brief.versions[0], number: 3, base: 2 });
    await refreshed();
    await refreshed();
    await expect(main.locator(".hb-chat-report"), "a removed report came back when its link's version arrived").toHaveCount(0);
    await besidePage.goto(origin + "/artifacts/long-brief");

    // Any number of hobs leaves room for the message box.
    extra = 40;
    await besidePage.setViewportSize({ width: 1280, height: 600 });
    await besidePage.reload();
    await inPanel("Chat with Extra 39").waitFor({ state: "attached" });
    const card = await panel.boundingBox(), send = await inPanel("Send").boundingBox();
    assert.ok(send.y + send.height <= card.y + card.height, "many hobs pushed Send out of the panel");
    const name = await hobName.boundingBox(), close = await inPanel("Close chat").boundingBox();
    assert.ok(close.x > name.x + name.width && close.y < card.y + 80, "many hobs pushed Close onto its own row");
    assert.deepEqual(errors, []);
    await besideContext.close();
  }
  console.log("Hob workspace: starter catalog, schedule receipts, daily brief, live job cards, teach once, chat, catch-up, approvals, files, sharing and recurring work passed.");
  // A stubbed Pip with mutable state stands in for the server: a write carrying a stale revision gets a 409,
  // so switching off and back on only works if the roster was refreshed between the two writes.
  {
    const deletePage = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    deletePage.setDefaultTimeout(18000);
    const deleteErrors = [];
    deletePage.on("pageerror", e => deleteErrors.push(e.message));
    const pip = { enabled: true, revision: 1, deleted: false, listFails: false, holdList: null, staleBots: null, marker: "", captured: null };
    const pipBot = () => ({ id: "pip", display_name: "Pip", description: "Writing and reports", enabled: pip.enabled, is_coordinator: false, group_id: "hollow", instructions: "", tools: [], may_message: [], revision: pip.revision });
    const hobs = [
      { id: "bracken", display_name: "Bracken", description: "Briefs & triage", enabled: true, is_coordinator: true, group_id: "hollow", instructions: "", tools: [], may_message: [], revision: 1 },
      { id: "fern", display_name: "Fern", description: "Research", enabled: true, is_coordinator: false, group_id: "hollow", instructions: "", tools: [], may_message: [], revision: 1 },
    ];
    const revisions = [];
    await deletePage.route(url => url.pathname === "/v1/bots", async route => {
      // Only the first read is held; later reads fall through to the failed or normal branch.
      const hold = pip.holdList; pip.holdList = null;
      // Signal arrival before waiting on the hold, so the write starts with the read in flight.
      if (hold) { pip.captured?.(); await hold; await route.fulfill({ json: { bots: pip.staleBots } }); }
      else if (pip.listFails) await route.fulfill({ status: 503, contentType: "application/json", body: JSON.stringify({ error: "roster unavailable" }) });
      else await route.fulfill({ json: { bots: pip.deleted ? hobs : [...hobs, pipBot()] } });
    });
    await deletePage.route(url => url.pathname === "/v1/bots/pip", async route => {
      const request = route.request();
      if (request.method() === "GET" && new URL(request.url()).searchParams.get("impact") === "delete") {
        await route.fulfill({ json: { queued_jobs: 2, schedules: 1, held_jobs: 1 } });
      } else if (request.method() === "GET") {
        await route.fulfill({ json: pipBot() });
      } else if (request.method() === "PATCH") {
        const patch = JSON.parse(request.postData() || "{}");
        revisions.push(patch.revision);
        if (patch.revision !== pip.revision) await route.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: "revision clash" }) });
        else { pip.enabled = patch.enabled ?? pip.enabled; pip.revision += 1; await route.fulfill({ json: pipBot() }); }
      } else if (request.method() === "DELETE") {
        pip.deleted = true;
        await route.fulfill({ status: 204 });
      } else {
        await route.fallback();
      }
    });
    // Renaming the seeded group while the marker is set marks the read that carried it.
    await deletePage.route(url => url.pathname === "/v1/groups", async route => {
      const response = await route.fetch();
      const original = await response.json();
      const groups = original.groups.map(g => g.id === "hollow" ? { ...g, name: pip.marker || g.name } : g);
      await route.fulfill({ response, json: { ...original, groups } });
    });
    // The snapshot is taken before the write, so the read that lands after one carries the older roster.
    // Each hold sets a unique marker; settle() waits for it to prove the stale read applied.
    let heldReads = 0;
    const holdStaleRead = async () => {
      let release;
      pip.staleBots = pip.deleted ? hobs : [...hobs, pipBot()];
      pip.marker = `Hollow ${++heldReads}`;
      const captured = new Promise(resolve => { pip.captured = resolve; });
      pip.holdList = new Promise(r => { release = r; });
      await deletePage.evaluate(() => window.dispatchEvent(new Event("lobslaw:chat-completed")));
      await captured;
      return async () => {
        release();
        // The marker shows only once the held read's loadContext has committed its groups.
        await deletePage.locator(".hb-workshop-name").filter({ hasText: pip.marker }).waitFor();
        pip.marker = "";
      };
    };
    await deletePage.goto(origin + "/hobs/pip");
    const working = deletePage.locator('[aria-labelledby="hob-working"]');
    await working.waitFor();
    await expect(working).toHaveAttribute("aria-checked", "true");
    // A failed roster re-read must not clobber the switch state the write itself reported.
    pip.listFails = true;
    const settleSwitch = await holdStaleRead();
    // The switch must reflect the write's own result, and the second write must carry the revision the server just issued.
    await working.click();
    await expect(working).toHaveAttribute("aria-checked", "false");
    // The stale read lands only now, after the write landed; the switch must not flip back on.
    await settleSwitch();
    await expect(working).toHaveAttribute("aria-checked", "false");
    pip.listFails = false;
    await working.click();
    await expect(working).toHaveAttribute("aria-checked", "true");
    assert.deepEqual(revisions, [1, 2], "switching back on sent a stale revision");
    // Deleting must state what the server really cancels: queued work and schedules, with held work left to finish.
    await deletePage.getByRole("button", { name: "Delete hob…", exact: true }).click();
    await expect(deletePage.getByText("2 queued jobs and 1 schedule will be cancelled")).toBeVisible();
    await expect(deletePage.getByText("1 job already under way is left to finish")).toBeVisible();
    const settleDelete = await holdStaleRead();
    await deletePage.getByRole("button", { name: "Delete hob", exact: true }).click();
    await deletePage.waitForURL(origin + "/hobs");
    // The stale read lands only now, after the delete landed; the hob must not return to the team.
    await settleDelete();
    await expect(deletePage.locator('article[aria-labelledby="team-pip"]')).toHaveCount(0);
    // Going back to the deleted hob's profile in the same session must not bring it back either.
    await deletePage.goBack();
    await deletePage.waitForURL(origin + "/hobs/pip");
    await expect(deletePage.getByRole("heading", { name: "Pip", exact: true })).toHaveCount(0);
    assert.deepEqual(deleteErrors, []);
    assert.deepEqual(cspViolations, []);
    await deletePage.close();
  }
} finally {
  await browser?.close();
  if (server.exitCode === null) { const done = once(server, "exit"); server.kill(); await done; }
  await rm(data, { recursive: true, force: true });
}
