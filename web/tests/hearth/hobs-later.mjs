// The hob pages left open or returned to, unclear deletes, and the hob's settings.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";
import { fakeRoster } from "./helpers/hobs-roster.mjs";

const only = process.env.ONLY?.split(",");
await workshop(async ({ browser, origin }) => {
  const failed = [];
  const open = async (path = "/hobs/fern", before) => {
    const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    page.setDefaultTimeout(4000);
    const fake = await fakeRoster(page);
    await before?.(page, fake);
    await page.goto(origin + path);
    await page.locator("h1").first().waitFor();
    return { page, fake };
  };
  const step = async (name, run) => {
    if (only && !only.includes(name.split(" ")[0])) return;
    try { await run(); console.log("ok  ", name); }
    catch (error) { failed.push(name); console.log("FAIL", name, "|", error.message.split("\n").slice(0, 3).join(" / ")); }
  };
  const soon = expect.configure({ timeout: 4000 });
  const see = (page, text) => soon(page.getByText(text).first()).toBeVisible();
  const may = page => page.getByRole("region", { name: /may do$/ });
  const card = page => page.locator(".hb-hob-card").filter({ hasText: "Fern" });
  const rest = page => page.getByRole("button", { name: "Rest for now" });
  const fern = (fake, change) => { fake.bots = fake.bots.map(b => b.id === "fern" ? { ...b, ...change } : b); };
  const comeBack = page => page.evaluate(() => dispatchEvent(new Event("focus")));
  const clock = page => page.clock.install();
  const remove = async page => {
    await page.getByRole("button", { name: "Delete hob…" }).click();
    await page.getByRole("button", { name: "Delete hob", exact: true }).click();
  };
  const settled = page => page.waitForTimeout(500);

  await step("1a the list catches up while left open, and on return", async () => {
    const { page, fake } = await open("/hobs", clock);
    await soon(card(page)).toContainText("Can use every tool");
    await settled(page);
    fern(fake, { tools: ["read_file"] });
    await page.clock.runFor(31_000);
    await soon(card(page)).toContainText("Can use: ");
    fern(fake, { tools: [] });
    await comeBack(page);
    await soon(card(page)).toContainText("Can use every tool");
    await page.close();
  });
  await step("1b a hob's own page catches up while left open", async () => {
    const { page, fake } = await open("/hobs/fern", clock);
    await soon(may(page)).toContainText("Every tool this node has");
    await settled(page);
    fern(fake, { tools: ["read_file"], revision: 2 });
    await page.clock.runFor(31_000);
    await soon(may(page)).toContainText("Only the tools named here.");
    await page.close();
  });
  await step("2 what is held back is this node's own GitHub write tools", async () => {
    const { page } = await open();
    await soon(may(page)).toContainText("Every tool this node has, except its own GitHub write tools, and tools kept for the lead.");
    await page.goto(origin + "/hobs");
    await soon(card(page)).toContainText("except its own GitHub write tools");
    await page.goto(origin + "/bots/fern?settings");
    await see(page, /Empty means every tool this node has, except its own GitHub write tools/);
    await page.close();
  });
  await step("6 a change of tools is said to apply from the next turn", async () => {
    const { page } = await open();
    await soon(may(page)).toContainText("Changes apply from the next turn.");
    await page.goto(origin + "/bots/fern?settings");
    await see(page, /Changes apply from the next turn/);
    await page.close();
  });
  await step("9a a list read mid-change keeps the hob resting", async () => {
    const { page, fake } = await open("/hobs/fern");
    await rest(page).waitFor();
    await settled(page);
    let release;
    fake.hold = new Promise(resolve => { release = resolve; });
    await rest(page).click();
    const read = page.waitForResponse(r => new URL(r.url()).pathname === "/v1/bots");
    // A finished chat reads the list again.
    await page.evaluate(() => dispatchEvent(new Event("lobslaw:chat-completed")));
    await read;
    await settled(page);
    await soon(page.getByRole("button", { name: "Wake up" })).toBeVisible();
    release();
    await page.close();
  });
  await step("9b after rest then delete, the delete has the last word", async () => {
    const { page, fake } = await open("/hobs/fern");
    await rest(page).waitFor();
    await settled(page);
    let release;
    fake.hold = new Promise(resolve => { release = resolve; });
    await rest(page).click();
    await expect.poll(() => fake.writes.length).toBe(1);
    // Only the rest is left waiting.
    fake.hold = undefined;
    await remove(page);
    await see(page, "Fern deleted");
    const answered = page.waitForResponse(r => r.request().method() === "PATCH");
    release();
    await answered;
    await settled(page);
    await see(page, "Fern deleted");
    await expect(page.getByText("could not be found")).toHaveCount(0);
    await page.close();
  });
  for (const [how, last] of [["late", "Fern deleted"], ["stuck", /Fern was not deleted\. No answer/]]) {
    await step(`4${how} an unclear delete is looked at again`, async () => {
      const { page, fake } = await open();
      fake.gateway = how;
      await remove(page);
      await see(page, "Could not tell yet whether Fern was deleted.");
      await expect(page.getByText(/was not deleted/)).toHaveCount(0);
      await expect(page.getByText(last).first()).toBeVisible({ timeout: 8000 });
      await page.close();
    });
  }
  await step("5 clearing the last tool asks before saving", async () => {
    const { page, fake } = await open("/bots/fern?settings", (_, fake) => fern(fake, { tools: ["read_file"] }));
    await page.getByRole("button", { name: /^Remove / }).click();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await see(page, "With no tools chosen, Fern may use every tool");
    await settled(page);
    assert.equal(fake.writes.length, 0);
    await soon(page.getByRole("button", { name: "Keep editing" })).toBeFocused();
    await page.getByRole("button", { name: "Keep editing" }).click();
    await soon(page.getByRole("button", { name: "Save", exact: true })).toBeFocused();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await page.getByRole("button", { name: "Save with every tool" }).click();
    await expect.poll(() => fake.writes.at(-1)?.body.tools).toEqual([]);
    await page.close();
  });
  await step("7 closing the settings takes them out of the address", async () => {
    const { page } = await open("/hobs/fern");
    await page.getByRole("link", { name: "Change what Fern may do" }).click();
    await soon(page.getByRole("heading", { name: "Settings", exact: true })).toBeFocused();
    await page.getByRole("button", { name: "Close", exact: true }).click();
    await soon(page).toHaveURL(origin + "/bots/fern");
    await page.goBack();
    await soon(page).toHaveURL(origin + "/hobs/fern");
    await page.close();
  });
  await step("8 a conflict keeps what was typed and can be saved again", async () => {
    const { page, fake } = await open("/bots/fern?settings");
    const about = page.getByRole("textbox", { name: "Instructions" }), role = page.getByRole("textbox", { name: "Description" });
    await about.fill("Mine");
    fern(fake, { revision: 2, description: "Theirs" });
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await see(page, /Someone else changed Fern while you were editing/);
    await soon(about).toHaveValue("Mine");
    await soon(role).toHaveValue("Theirs");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect.poll(() => [fake.bots[1].instructions, fake.bots[1].description]).toEqual(["Mine", "Theirs"]);
    await page.close();
  });
  await step("10 a kept note says it is not saved", async () => {
    const { page } = await open();
    await page.getByRole("textbox", { name: "Standing notes" }).fill("Half written");
    await see(page, "Not saved yet.");
    await page.close();
  });
  await step("11 after a long absence nobody is called free until read", async () => {
    let hold;
    const { page } = await open("/hobs/pip", async page => {
      await page.clock.install();
      await page.addInitScript(() => Object.defineProperty(document, "hidden", { get: () => window.away === true }));
      await page.route(url => /^\/v1\/(hearth|task-approvals|bots\/activity|activity)/.test(url.pathname), async route => { await hold; await route.fallback(); });
    });
    await see(page, "Ready for a job");
    await page.evaluate(() => { window.away = true; });
    await page.clock.fastForward(120_000);
    let release;
    hold = new Promise(resolve => { release = resolve; });
    await page.evaluate(() => { window.away = false; document.dispatchEvent(new Event("visibilitychange")); });
    await see(page, "Checking…");
    await expect(page.getByText("Ready for a job")).toHaveCount(0);
    release();
    await see(page, "Ready for a job");
    await page.close();
  });
  await step("3 queued work is not called unfinished", async () => {
    for (const [state, words] of [["queued", "Waiting until they’re back: "], ["admitted", "Waiting until they’re back: "], ["working", "Still finishing "]]) {
      const { page } = await open("/hobs/fern", async (page, fake) => {
        fern(fake, { enabled: false });
        await page.route(url => url.pathname === "/v1/hearth", async route => {
          if (route.request().method() !== "GET") return route.fallback();
          const response = await route.fetch(), now = await response.json();
          await route.fulfill({ response, json: { ...now, jobs: [{ id: "j1", bot: "fern", team: "hollow", title: "Price scan", outcome: "x", state, created: new Date().toISOString() }] } }).catch(() => {});
        });
      });
      await see(page, words + "Price scan");
      await page.close();
    }
  });
  await step("S the sample says it has no tool list", async () => {
    const page = await browser.newPage({ serviceWorkers: "block" });
    page.setDefaultTimeout(4000);
    await page.goto(origin + "/hobs/fern");
    await see(page, "The sample workshop has no tool list.");
    await page.close();
  });

  assert.deepEqual(failed, []);
});
