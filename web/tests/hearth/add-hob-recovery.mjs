// Adding a hob: lost and refused replies, leaving, focus and drafts.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { EVERY, workshopOf } from "./helpers/add-hob.mjs";
import { steps, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  const open = workshopOf(browser, origin);
  const panel = page => page.locator(".hb-add-hob-panel");
  const card = (page, name) => page.getByRole("group", { name: "Who to add" }).getByRole("button", { name: new RegExp(`^${name}`) });
  const welcome = (page, name = "Researcher") => panel(page).getByRole("button", { name: `Welcome ${name} in` });
  // Waits for the add page to go, so returning mounts it afresh.
  const toHobs = async page => {
    await page.getByRole("banner").getByRole("link", { name: "Hobs", exact: true }).click();
    await expect(page.locator(".hb-add-hob")).toHaveCount(0);
  };
  const at = async options => {
    const opened = await open(options);
    opened.page.setDefaultTimeout(4000);
    await opened.page.goto(origin + "/bots/new");
    await welcome(opened.page).waitFor();
    return opened;
  };
  const held = world => { let release; world.hold = new Promise(resolve => { release = resolve; }); return release; };
  const { step, done } = steps(browser);

  await step("A1 a lost reply for a hob that was not made can be sent again", async () => {
    const { page, world } = await at();
    world.reply = "lost-unmade";
    await welcome(page).click();
    await panel(page).getByRole("alert").filter({ hasText: "did not find Researcher among your hobs" }).waitFor();
    world.reply = "ok";
    await panel(page).getByRole("button", { name: "Send Researcher again" }).click();
    await page.waitForURL(origin + "/bots/researcher", { timeout: 4000 });
  });

  await step("A2 an older hob arriving late does not replace the one asked for", async () => {
    const { page, world } = await at();
    world.reply = "lost-unmade";
    await welcome(page).click();
    await panel(page).getByRole("alert").filter({ hasText: "did not find" }).waitFor();
    world.made.push({ ...world.sent[0], enabled: true, revision: "1", may_message: [] });
    world.reply = "ok";
    await card(page, "Watchkeeper").click();
    await welcome(page, "Watchkeeper").click();
    await panel(page).getByRole("alert").filter({ hasText: "Researcher arrived after all. Watchkeeper has not been added." }).waitFor();
    assert.equal(page.url(), origin + "/bots/new");
    await welcome(page, "Watchkeeper").click();
    await page.waitForURL(origin + "/bots/watchkeeper", { timeout: 4000 });
  });

  await step("A3 focus stays in the panel after listing tools again", async () => {
    const { page, world } = await open();
    page.setDefaultTimeout(4000);
    world.tools = null;
    await page.goto(origin + "/bots/new");
    const again = panel(page).getByRole("button", { name: "Try again" });
    await again.waitFor();
    world.tools = EVERY;
    await again.focus();
    await page.keyboard.press("Enter");
    await welcome(page).waitFor();
    await expect(panel(page).getByRole("heading", { level: 2 })).toBeFocused();
  });

  await step("A4 accents are dropped, and a name with no usable letters asks for an ID", async () => {
    const { page } = await at();
    await card(page, "Your own hob").click();
    await page.getByLabel("Name", { exact: true }).fill("Zoë");
    await expect(page.getByLabel("ID", { exact: true })).toHaveValue("zoe");
    await card(page, "Researcher").click();
    await page.getByLabel("Name", { exact: true }).fill("日本");
    await panel(page).getByText("Give it an ID.").waitFor();
    await expect(page.getByLabel("ID", { exact: true })).toBeVisible();
  });

  await step("A5 a refusal stays with its own card", async () => {
    const { page, world } = await at();
    const release = held(world);
    world.reply = "refused";
    await welcome(page).click();
    await card(page, "Watchkeeper").click();
    release();
    await page.getByText("Researcher was not added. instructions are too long").waitFor();
    await expect(panel(page).getByRole("alert")).toHaveCount(0);
    await card(page, "Researcher").click();
    await panel(page).getByRole("alert").filter({ hasText: "instructions are too long" }).waitFor();
  });

  await step("A6 a failure is told wherever the person has gone", async () => {
    const { page, world } = await at();
    const release = held(world);
    world.reply = "refused";
    await welcome(page).click();
    await toHobs(page);
    release();
    await page.getByText("Researcher was not added. instructions are too long").waitFor();
  });

  await step("A7 what was typed is still there on return, and a send is not repeated", async () => {
    const { page, world } = await at();
    await page.getByLabel("Name", { exact: true }).fill("Sorrel");
    await toHobs(page);
    await page.goBack();
    await expect(page.getByLabel("Name", { exact: true })).toHaveValue("Sorrel");
    const release = held(world);
    await welcome(page, "Sorrel").click();
    await toHobs(page);
    await page.goBack();
    await expect(panel(page).getByRole("button", { name: "Welcoming…" })).toBeVisible();
    await panel(page).getByRole("button", { name: "Welcoming…" }).click({ force: true });
    release();
    await page.getByText("Sorrel created").waitFor();
    await expect(page.getByLabel("Name", { exact: true })).toHaveValue("Researcher");
    assert.equal(world.sent.length, 1);
  });

  await step("A8 a slow list of hobs does not hold up a finished add", async () => {
    const { page, world } = await at();
    await page.route("**/v1/bots", route => route.request().method() === "POST" ? route.fallback() : new Promise(() => {}));
    await welcome(page).click();
    await page.waitForURL(origin + "/bots/researcher", { timeout: 4000 });
    assert.equal(world.sent.length, 1);
  });

  await step("A16 a refusal for a hob that did land is not called a failure", async () => {
    const { page, world } = await at();
    world.reply = "refused-landed";
    await welcome(page).click();
    await page.waitForURL(origin + "/bots/researcher", { timeout: 4000 });
    assert.equal(world.sent.length, 1);
  });

  done();
});
console.log("Add a hob: lost and refused replies, leaving mid-send, focus and drafts passed.");
