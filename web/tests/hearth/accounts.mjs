// One account's work never reaches the next one signed in here.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { gate, request } from "./helpers/requests.mjs";
import { steps, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  const { step, done } = steps(browser);
  /** Tabs that share one sign-in, as the browser's cookie does. */
  const shared = async () => {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block" });
    const world = { who: "user:ann", next: "user:ben", down: false };
    await context.route("**/v1/session", async route => {
      if (route.request().method() === "GET") await world.wait;
      if (route.request().method() === "POST") world.who = world.next;
      else if (world.down) return route.fulfill({ status: 500, json: { error: "down" } });
      return world.who ? route.fulfill({ json: { user_id: world.who } }) : route.fulfill({ status: 401, json: { error: "unauthorized" } });
    });
    return { context, world, page: await context.newPage() };
  };
  const brief = page => page.getByLabel("What needs doing?");
  const composer = page => page.getByRole("textbox", { name: "Message", exact: true });
  const code = page => page.getByLabel("One-time code");
  const inside = page => page.locator(".hb-tabs").first().waitFor();
  const signIn = async page => {
    await code(page).fill("1234567890123456");
    await page.getByRole("button", { name: "Sign in", exact: true }).click();
  };
  /** Makes the next page slow, so the old one has time to act. */
  const slowly = async context => {
    const left = gate(), next = gate();
    await context.route(`${origin}/`, async route => { left.release(); await next.held; await route.continue(); });
    return { left, next };
  };
  const back = page => page.evaluate(() => window.dispatchEvent(new Event("focus")));
  /** A mark that only a new page load removes. */
  const mark = page => page.evaluate(() => { window.sameLoad = true; });
  const reloaded = page => expect.poll(() => page.evaluate(() => window.sameLoad ?? false).catch(() => true)).toBe(false);

  await step("coming back starts a new page only for another account", async () => {
    const { context, world, page } = await shared();
    await page.goto(`${origin}/jobs/new`);
    await brief(page).fill("Ann's private job");
    await mark(page);
    await Promise.all([page.waitForResponse("**/v1/session"), back(page)]);
    await expect(brief(page)).toHaveValue("Ann's private job");
    world.who = "user:ben";
    // Ben has already turned alerts on here.
    await page.evaluate(() => localStorage.setItem("lobslaw:push-owner", "user:ben"));
    const { left, next } = await slowly(context);
    await back(page);
    await left.held;
    // Long enough for the old page to undo them.
    await new Promise(resolve => setTimeout(resolve, 500));
    next.release();
    await reloaded(page);
    await page.waitForURL(`${origin}/`);
    await inside(page);
    assert.equal(await page.evaluate(() => localStorage.getItem("lobslaw:push-owner")), "user:ben");
    await context.close();
  });

  await step("the same account signing in again keeps the page", async () => {
    const { context, world, page } = await shared();
    await page.goto(`${origin}/jobs`);
    await inside(page);
    await mark(page);
    world.who = "";
    world.next = "user:ann";
    await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
    await signIn(page);
    await inside(page);
    assert.equal(page.url(), `${origin}/jobs`);
    assert.equal(await page.evaluate(() => window.sameLoad), true);
    await context.close();
  });

  await step("a refused read shows sign-in, and an old answer never undoes it", async () => {
    const { context, world, page } = await shared();
    await page.goto(`${origin}/jobs`);
    await inside(page);
    await page.evaluate(() => localStorage.setItem("lobslaw:push-owner", "user:ann"));
    world.who = "";
    world.next = "user:ann";
    await context.route("**/v1/hearth", route => world.who ? route.continue() : route.fulfill({ status: 401, json: { error: "unauthorized" } }));
    await code(page).waitFor({ timeout: 15_000 });
    await expect.poll(() => page.evaluate(() => localStorage.getItem("lobslaw:push-owner"))).toBe(null);
    // Trouble asking who is signed in is not theirs to read here.
    world.down = true;
    await Promise.all([page.waitForResponse("**/v1/session"), back(page)]);
    await expect(page.getByRole("alert")).toHaveCount(0);
    world.down = false;
    const { held, release } = gate();
    await context.route("**/v1/session", async route => {
      if (route.request().method() === "POST") return route.fallback();
      await held;
      await route.fulfill({ status: 401, json: { error: "unauthorized" } });
    });
    const asked = page.waitForRequest("**/v1/session");
    await back(page);
    await asked;
    await signIn(page);
    await inside(page);
    await Promise.all([page.waitForResponse("**/v1/session"), release()]);
    await expect(code(page)).toHaveCount(0);
    await inside(page);
    await context.close();
  });

  await step("signing in in one tab changes the others, though the server can't be asked", async () => {
    const { context, world, page: first } = await shared();
    await first.goto(`${origin}/jobs/new`);
    await brief(first).fill("Ann's private job");
    await mark(first);
    world.who = "";
    const second = await context.newPage();
    await second.goto(origin);
    await code(second).waitFor();
    world.down = true;
    await signIn(second);
    await expect(code(second)).toHaveCount(0);
    await reloaded(first);
    await first.getByRole("button", { name: "Try now" }).waitFor();
    await expect(brief(first)).toHaveCount(0);
    await context.close();
  });

  await step("an answer in doubt is not told to the next account", async () => {
    const { context, world, page } = await shared();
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
    world.who = "";
    await page.evaluate(() => window.dispatchEvent(new Event("online")));
    await signIn(page);
    await inside(page);
    assert.equal(await told.count(), 0, "the last account's answer was shown to the next");
    await context.close();
  });

  await step("a change still queued is refused before the switch is noticed", async () => {
    const { context, world, page } = await shared(), sent = [], saves = gate(), looks = gate();
    // The gateway refuses a page whose account isn't the one signed in.
    await context.route("**/v1/hearth/preferences", async route => {
      const as = decodeURIComponent(route.request().headers()["x-hob-account"] ?? ""), took = as === world.who;
      sent.push({ as, took, change: Object.keys(route.request().postDataJSON()) });
      await saves.held;
      await route.fulfill(took ? { json: { saved: true } } : { status: 412, json: { error: "another account is signed in here now" } });
    });
    await page.goto(`${origin}/settings/delivery`);
    await page.getByRole("switch", { name: "Delivery sound" }).click();
    await expect.poll(() => sent.length).toBe(1);
    await page.getByRole("switch", { name: "Quiet hours" }).click();
    await mark(page);
    world.who = "user:ben";
    world.wait = looks.held;
    await Promise.all([page.waitForRequest("**/v1/session"), back(page)]);
    saves.release();
    await expect.poll(() => sent.length).toBe(2);
    assert.deepEqual(sent.map(({ as, took }) => [as, took]), [["user:ann", true], ["user:ann", false]]);
    assert.notDeepEqual(sent[0].change, sent[1].change);
    looks.release();
    await reloaded(page);
    await inside(page);
    assert.equal(sent.length, 2);
    await context.close();
  });

  await step("an old page hears of the switch from the server's refusal", async () => {
    const { context, world, page } = await shared();
    await context.route("**/v1/hearth", route => route.request().headers()["x-hob-account"] === encodeURIComponent(world.who)
      ? route.continue() : route.fulfill({ status: 412, json: { error: "another account is signed in here now" } }));
    await page.goto(`${origin}/jobs`);
    await inside(page);
    await mark(page);
    world.who = "user:ben";
    // No focus, message or network change: only the page's own next read.
    await expect.poll(() => page.evaluate(() => window.sameLoad ?? false).catch(() => true), { timeout: 15_000 }).toBe(false);
    await inside(page);
    await context.close();
  });

  await step("work still being sent stops with its account", async () => {
    const { context, world, page } = await shared(), sent = [], saves = gate(), chats = gate();
    await context.route("**/v1/hearth/preferences", async route => {
      sent.push([world.who, "preference"]);
      await saves.held;
      await route.fulfill({ json: { saved: true } });
    });
    await context.route(url => url.pathname === "/v1/chat-turns", async route => {
      if (route.request().method() !== "POST") return route.continue();
      sent.push([world.who, "message"]);
      await chats.held;
      await route.abort();
    });
    await page.goto(`${origin}/settings/delivery`);
    await page.getByRole("switch", { name: "Delivery sound" }).click();
    await page.getByRole("switch", { name: "Quiet hours" }).click();
    await page.getByRole("navigation").getByRole("link", { name: "Home", exact: true }).first().click();
    await page.keyboard.press("Control+k");
    await page.keyboard.type("Ann's private question");
    await page.getByRole("option", { name: /Ask/ }).first().click();
    await expect(composer(page)).toHaveValue("Ann's private question");
    await page.getByRole("button", { name: "Send", exact: true }).click();
    await expect.poll(() => sent.length).toBe(2);
    world.who = "user:ben";
    const { left, next } = await slowly(context);
    await back(page);
    await left.held;
    saves.release();
    chats.release();
    await new Promise(resolve => setTimeout(resolve, 1500));
    next.release();
    await inside(page);
    assert.deepEqual(sent.map(([who]) => who), ["user:ann", "user:ann"]);
    await context.close();
  });

  await step("words offered for a message are offered once", async () => {
    const { context, world, page } = await shared();
    await page.goto(origin);
    await inside(page);
    await page.keyboard.press("Control+k");
    await page.keyboard.type("Ann's private question");
    await page.getByRole("option", { name: /Ask/ }).first().click();
    await expect(composer(page)).toHaveValue("Ann's private question");
    const room = page.url();
    await composer(page).fill("");
    world.who = "user:ben";
    await page.goto(origin);
    await inside(page);
    await page.goBack();
    await page.waitForURL(room);
    await expect(composer(page)).toBeEditable();
    await expect(composer(page)).toHaveValue("");
    await context.close();
  });

  await done();
});
