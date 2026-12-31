// Watch for a change: the sentence, the section below, a test read, saving, late answers and focus.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, snapshot }) => {
  const open = async (options = {}) => {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    return context.newPage();
  };
  const parts = page => ({
    button: name => page.getByRole("button", { name, exact: true }),
    field: name => page.getByLabel(name, { exact: true }),
    section: page.getByText("Needs a password or a fix?", { exact: true }),
  });

  for (const [width, height] of [[1440, 900], [1024, 768], [390, 844]]) {
    for (const colorScheme of ["light", "dark"]) {
      const page = await open({ viewport: { width, height }, colorScheme });
      await page.goto(origin + "/schedules/monitor");
      const { button, field, section } = parts(page);
      await page.getByRole("heading", { level: 1, name: "Watch for a change", exact: true }).waitFor();
      assert.equal(await page.locator("h1").count(), 1);
      await expect(page.getByRole("link", { name: "A job", exact: true })).toBeVisible();
      await button("Fill sample connection").click();
      await section.click();
      await field("Apply a specific fix on a match").check();
      await field("Name for this watch").fill("averylongunbrokenwatchname".repeat(5));
      // The sky's words sit on their haze, so only the card is measured.
      await assertHobAccessibility(page, ".hb-surface");
      const sideways = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      assert.ok(sideways <= 0, `Watch scrolls sideways at ${width}px`);
      await page.context().close();
    }
  }

  const page = await open();
  const { button, field, section } = parts(page);
  await page.goto(origin + "/schedules/monitor?bot=fern");
  await expect(field("Hob")).toHaveValue("fern");

  // A missing field inside the closed section opens it rather than doing nothing.
  await button("Fill sample connection").click();
  await section.click();
  await field("Apply a specific fix on a match").check();
  await section.click();
  await button("Start watching").click();
  await expect(field("On a match, run this exact action once and check the result.")).toBeVisible();
  assert.equal((await snapshot()).monitors?.length ?? 0, 0);

  // A late test answer says nothing about newer fields.
  let release, asked = 0;
  const held = new Promise(resolve => { release = resolve; });
  await page.route("**/v1/hearth/test-monitor", async route => {
    asked++;
    if (asked > 1) return route.continue();
    const response = await route.fetch();
    await held;
    await route.fulfill({ response });
  });
  await button("Try it now").click();
  await expect.poll(() => asked).toBe(1);
  await field("Value to wait for (optional)").fill("outage");
  release();
  await expect(button("Try it now")).not.toHaveAttribute("aria-disabled", "true");
  assert.equal(await page.getByText(/^Tried just now/).count(), 0, "a late answer described newer fields");
  await button("Try it now").click();
  await page.getByText("Tried just now. It says “healthy”, so Fern would stay quiet for now.", { exact: true }).waitFor();

  // A refused save keeps what was typed and the focus.
  let reply = "refused";
  const posts = [];
  await page.route("**/v1/hearth/monitors", route => {
    posts.push(route.request().postDataJSON());
    return reply === "refused" ? route.fulfill({ status: 409, json: { error: "monitor limit reached" } }) : route.continue();
  });
  await field("Value to wait for (optional)").fill("failure");
  // Editing took back the consent to the exact fix.
  await expect(field("On a match, run this exact action once and check the result.")).not.toBeChecked();
  await field("On a match, run this exact action once and check the result.").check();
  await field("Key or token").fill("test-only-token");
  await field("On a match, run this exact action once and check the result.").check();
  await button("Start watching").focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("alert")).toContainText("monitor limit reached");
  await expect(button("Start watching")).toBeFocused();
  await expect(field("Key or token")).toHaveValue("test-only-token");
  reply = "sent";
  await button("Start watching").dblclick();
  await page.waitForURL(origin + "/schedules");
  assert.equal(posts.length, 2, "a double press saved twice");
  assert.equal(posts[1].fixUrl, "sample://reset");
  assert.equal(posts[1].consent, true);
  const { monitors } = await snapshot();
  assert.equal(monitors.length, 1);
  assert.equal(monitors[0].bot, "fern");
  assert.ok(!JSON.stringify(monitors).includes("test-only-token"), "the server handed the credential back");
  await page.goto(origin + "/schedules/monitor");
  await expect(field("Key or token")).toHaveValue("");
  await page.context().close();
});
