// One account's unsent work never reaches the next one signed in here.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { gate, request } from "./helpers/requests.mjs";
import { steps, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  const { step, done } = steps(browser);
  /** Tabs that share one sign-in, as the browser's cookie does. */
  const shared = async (who = "user:ann") => {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block" });
    const world = { who };
    await context.route("**/v1/session", route => {
      if (route.request().method() === "POST") world.who = "user:ben";
      return world.who ? route.fulfill({ json: { user_id: world.who } }) : route.fulfill({ status: 401, json: { error: "unauthorized" } });
    });
    return { context, world };
  };
  const brief = page => page.getByLabel("What needs doing?");
  const signIn = async page => {
    await page.getByLabel("One-time code").fill("1234567890123456");
    await page.getByRole("button", { name: "Sign in", exact: true }).click();
  };
  const back = page => page.evaluate(() => window.dispatchEvent(new Event("focus")));

  await step("an unsent job is dropped once another account is found", async () => {
    const { context, world } = await shared(), page = await context.newPage();
    await page.goto(`${origin}/jobs/new`);
    await brief(page).fill("Ann's private job");
    // Coming back to the same account loses nothing.
    await Promise.all([page.waitForResponse("**/v1/session"), back(page)]);
    await expect(brief(page)).toHaveValue("Ann's private job");
    world.who = "user:ben";
    await back(page);
    await expect(brief(page)).toHaveValue("");
    await context.close();
  });

  await step("signing in in one tab changes the others at once", async () => {
    const { context, world } = await shared(), first = await context.newPage();
    await first.goto(`${origin}/jobs/new`);
    await brief(first).fill("Ann's private job");
    world.who = "";
    const second = await context.newPage();
    await second.goto(origin);
    await signIn(second);
    await expect(brief(first)).toHaveValue("");
    await context.close();
  });

  await step("an answer in doubt is not told to the next account", async () => {
    const { context, world } = await shared(), page = await context.newPage();
    const asked = request("a"), { held, release } = gate();
    await context.route(url => url.pathname === "/v1/task-approvals", route => route.fulfill({ json: { records: world.who === "user:ann" ? [asked] : [] } }));
    await context.route(url => /^\/v1\/task-approvals\/a/.test(url.pathname), async route => {
      if (route.request().method() !== "POST") return route.fulfill({ json: { record: asked } });
      await held;
      await route.abort();
    });
    await page.goto(`${origin}/approvals/a`);
    const allow = page.getByRole("button", { name: "Allow once", exact: true });
    await expect(allow).not.toHaveAttribute("aria-disabled", "true");
    await allow.click();
    await page.getByRole("main").getByRole("link", { name: "All requests" }).click();
    release();
    const told = page.getByRole("alert").filter({ hasText: "wasn’t confirmed" });
    await told.waitFor();
    // The session ends while the page is offline.
    world.who = "";
    await page.evaluate(() => window.dispatchEvent(new Event("online")));
    await signIn(page);
    await page.getByRole("heading", { level: 1 }).waitFor();
    await expect(page.locator(".hb-tabs").first()).toBeVisible();
    assert.equal(await told.count(), 0, "the last account's answer was shown to the next");
    await context.close();
  });

  await done();
});
