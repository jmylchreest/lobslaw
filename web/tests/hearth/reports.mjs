// A report's own page: reading, revising, comparing, keeping and sharing it.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { openSettings, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post }) => {
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const switchAccount = async (name) => {
    // Settings first moves to its own address, which is not the reload.
    await button(name).waitFor();
    const reloaded = page.waitForEvent("framenavigated", frame => frame === page.mainFrame());
    await button(name).click();
    await reloaded;
    await page.getByRole("heading", { name: "Settings", exact: true }).waitFor();
  };
  await post("/v1/hearth/deliveries/support-report", { archived: true });
  const path = "/artifacts/support-report";
  await page.goto(origin + path);
  await page.getByRole("heading", { name: "What people keep asking us", level: 1, exact: true }).waitFor();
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
  await button("Show version 2").click();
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
  await openSettings(page);
  await switchAccount("Use sample reviewer");
  await page.goto(restricted);
  await page.getByRole("heading", { name: "What people keep asking us" }).waitFor();
  assert.match(await page.locator("main").innerText(), /Shared report · version 2/i);
  await openSettings(page);
  await switchAccount("Use sample owner");
  await page.goto(origin+path);
  await button("Share").click();
  // Slow and refused answers, and a report that changes while it is open.
  {
    const reportContext = await browser.newContext({ viewport: { width: 390, height: 844 }, serviceWorkers: "block" });
    const reportPage = await reportContext.newPage();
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
    await press("Show version 2").click();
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
  await openSettings(page);
  await switchAccount("Use sample reviewer");
  const denied = page.waitForResponse(r => r.request().method() === "GET" && new URL(r.url()).pathname.startsWith("/v1/hearth/shared/"));
  await page.goto(restricted);
  assert.equal((await denied).status(), 404, "the revoked reviewer can still open the saved URL");
  await page.getByRole("main").getByText("This version is unavailable to your account.", { exact: true }).waitFor();
  assert.equal(await page.getByRole("heading", { name: "What people keep asking us" }).count(), 0);
});
