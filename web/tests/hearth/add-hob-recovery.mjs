// Adding a hob: lost and refused replies, leaving, focus and drafts.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { EVERY, workshopOf } from "./helpers/add-hob.mjs";
import { answeredOnLeaving } from "./helpers/leaving.mjs";
import { assertHobAccessibility, steps, workshop } from "./workshop.mjs";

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
    // Off until the tools are listed, and an off button takes no focus.
    await expect(welcome(opened.page)).toBeEnabled();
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

  await step("a reply landing just as you leave does not bring you back", async () => {
    const { page } = await open();
    await answeredOnLeaving(page, "/v1/bots");
    await page.goto(origin + "/bots/new");
    await welcome(page).click();
    await page.waitForFunction(() => window.answered);
    await page.getByRole("banner").getByRole("link", { name: "Hobs", exact: true }).click();
    await page.getByText("Researcher created").waitFor();
    await expect(page.locator(".hb-add-hob")).toHaveCount(0);
    assert.equal(page.url(), origin + "/hobs");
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

  for (const reply of ["timeout", "timeout-old"]) await step(`a hob that lands after a ${reply} is not called taken or added twice`, async () => {
    const { page, world } = await at();
    world.reply = reply;
    await welcome(page).click();
    await panel(page).getByRole("alert").filter({ hasText: "did not find Researcher among your hobs. It may still arrive." }).waitFor();
    world.made.push({ ...world.sent[0], enabled: true, revision: "1", may_message: [] });
    await panel(page).getByRole("button", { name: "Send Researcher again" }).click();
    await page.waitForURL(origin + "/bots/researcher", { timeout: 4000 });
    assert.equal(world.sent.length, 1);
  });

  await step("two lost sends are both remembered", async () => {
    const { page, world } = await at();
    world.reply = "timeout";
    await welcome(page).click();
    await panel(page).getByRole("alert").filter({ hasText: "did not find Researcher" }).waitFor();
    await card(page, "Watchkeeper").click();
    await welcome(page, "Watchkeeper").click();
    await panel(page).getByRole("alert").filter({ hasText: "did not find Watchkeeper" }).waitFor();
    await expect(panel(page).getByRole("alert").filter({ hasText: "did not find Researcher" })).toBeVisible();
    await expect(panel(page).getByRole("button", { name: "Send Watchkeeper again" })).toBeVisible();
    await card(page, "Researcher").click();
    await expect(panel(page).getByRole("button", { name: "Send Researcher again" })).toBeVisible();
  });

  await step("a refused second try leaves the first unsettled", async () => {
    const { page, world } = await at();
    world.reply = "timeout";
    await welcome(page).click();
    const again = panel(page).getByRole("button", { name: "Send Researcher again" });
    await again.waitFor();
    world.reply = "refused";
    await again.click();
    await panel(page).getByRole("alert").filter({ hasText: "This try was refused: instructions are too long." }).waitFor();
    await expect(panel(page).getByRole("alert").filter({ hasText: "It may still arrive." })).toBeVisible();
    await expect(again).toBeVisible();
  });

  await step("text written after a lost reply is kept when the first send lands", async () => {
    const { page, world } = await at();
    // The late hob fills the workshop.
    world.hobs = 9;
    world.reply = "timeout";
    await welcome(page).click();
    const again = panel(page).getByRole("button", { name: "Send Researcher again" });
    await again.waitFor();
    await panel(page).locator("summary").click();
    const instructions = page.getByLabel("Instructions", { exact: true });
    await instructions.fill("My much better instructions.");
    world.made.push({ ...world.sent[0], enabled: true, revision: "1", may_message: [] });
    world.reply = "ok";
    await again.focus();
    await page.keyboard.press("Enter");
    const told = panel(page).getByRole("alert").filter({ hasText: "Researcher was added with the text you sent earlier. Your newer text is still here, to copy to its page." });
    await told.waitFor();
    await expect(panel(page)).not.toContainText("has not been added");
    await expect(panel(page)).not.toContainText("already have a hob");
    await expect(instructions).toHaveValue("My much better instructions.");
    await expect(panel(page).getByText("Open Researcher to change it.")).toBeFocused();
    assert.equal(world.sent.length, 1);
    await assertHobAccessibility(page);
    await instructions.fill("Better still.");
    await told.getByRole("link", { name: "Open Researcher" }).click();
    await page.waitForURL(origin + "/bots/researcher");
    await page.goBack();
    await expect(told).toBeVisible();
  });

  await step("a hob that lands with other tools than its card lists says so", async () => {
    const { page, world } = await at();
    world.reply = "timeout";
    await welcome(page).click();
    await panel(page).getByRole("button", { name: "Send Researcher again" }).waitFor();
    // The node loses a tool while they are away.
    world.tools = EVERY.filter(name => name !== "web_search");
    await toHobs(page);
    await page.goBack();
    await panel(page).getByText("Not available here, so it starts without: Search the web.").waitFor();
    // The first send lands after the look, refusing the second.
    const release = held(world);
    await panel(page).getByRole("button", { name: "Send Researcher again" }).click();
    await expect.poll(() => world.sent.length).toBe(2);
    world.made.push({ ...world.sent[0], enabled: true, revision: "1", may_message: [] });
    release();
    const told = panel(page).getByRole("alert").filter({ hasText: "Researcher was added as you sent it earlier." });
    await expect(told).toContainText("not the ones its card lists now: Search the web, Read a web page, Check the time.");
    assert.equal(page.url(), origin + "/bots/new");
    await assertHobAccessibility(page);
    await told.getByRole("link", { name: "Open Researcher" }).click();
    await page.waitForURL(origin + "/bots/researcher");
  });

  await step("a hob being sent cannot be edited, and another card can", async () => {
    const { page, world } = await at();
    const release = held(world);
    await welcome(page).click();
    const box = page.getByLabel("Name", { exact: true });
    await expect(box).toHaveJSProperty("readOnly", true);
    await box.focus();
    await page.keyboard.type("Sorrel");
    await expect(box).toHaveValue("Researcher");
    await card(page, "Watchkeeper").click();
    await box.fill("Sorrel");
    release();
    await page.getByText("Researcher created").waitFor();
    assert.equal(page.url(), origin + "/bots/new");
    await expect(box).toHaveValue("Sorrel");
  });

  await step("focus goes to why when a refusal disables the button", async () => {
    const { page, world } = await at();
    world.reply = "full";
    await welcome(page).focus();
    await page.keyboard.press("Enter");
    await expect(panel(page).getByText("There is no room until a hob is moved or removed.")).toBeFocused();
    await expect(welcome(page)).toBeDisabled();
  });

  await step("focus goes to the name when its ID is taken", async () => {
    const { page, world } = await at();
    world.made.push({ id: "researcher", display_name: "Another", description: "", instructions: "Other", group_id: "hollow", tools: [], enabled: true, revision: "1", may_message: [] });
    await welcome(page).focus();
    await page.keyboard.press("Enter");
    await panel(page).getByRole("alert").filter({ hasText: "The ID researcher is already taken." }).waitFor();
    await expect(page.getByLabel("Name", { exact: true })).toBeFocused();
  });

  await step("nothing can be typed before the workshop is known", async () => {
    const { page } = await open();
    page.setDefaultTimeout(4000);
    let release, down = true;
    const wait = new Promise(resolve => { release = resolve; });
    await page.route("**/v1/groups", async route => { await wait; return down ? route.fulfill({ status: 503, json: { error: "offline" } }) : route.fallback(); });
    await page.goto(origin + "/bots/new");
    await page.getByRole("status").filter({ hasText: "Checking who lives here" }).waitFor();
    await expect(page.locator(".hb-add-hob")).toHaveCount(0);
    release();
    const problem = page.getByRole("region", { name: "Couldn’t read your workshop" });
    await problem.waitFor();
    await assertHobAccessibility(page);
    down = false;
    await problem.getByRole("button", { name: "Try again" }).click();
    await welcome(page).waitFor();
    await expect(page.locator("body")).not.toBeFocused();
  });

  await step("a hob cannot have the ID of this page", async () => {
    const { page } = await at();
    await card(page, "Your own hob").click();
    await page.getByLabel("Name", { exact: true }).fill("New");
    await page.getByLabel("Instructions", { exact: true }).fill("Tend the garden.");
    await panel(page).getByText("The ID “new” is this page’s own address. Change the name or the ID.").waitFor();
    await expect(welcome(page, "New")).toBeDisabled();
  });

  // Requests to these paths are taken and never answered.
  const silent = async (page, method, ...paths) => {
    let hung = true;
    await page.addInitScript(() => {
      const real = AbortSignal.timeout.bind(AbortSignal);
      AbortSignal.timeout = ms => real(Math.min(ms, 1500));
    });
    await page.route(url => paths.includes(url.pathname), route => {
      if (!hung || method && route.request().method() !== method) return route.fallback();
    });
    return () => { hung = false; };
  };

  await step("a send that is never answered is given up on", async () => {
    const { page, world } = await open();
    page.setDefaultTimeout(6000);
    const answer = [await silent(page, "POST", "/v1/bots"), await silent(page, undefined, "/v1/bots/researcher")];
    await page.goto(origin + "/bots/new");
    await welcome(page).click();
    await panel(page).getByRole("alert").filter({ hasText: "we cannot tell whether Researcher was added" }).waitFor();
    answer.forEach(start => start());
    await panel(page).getByRole("button", { name: "Check for Researcher" }).click();
    await panel(page).getByRole("button", { name: "Send Researcher again" }).click();
    await page.waitForURL(origin + "/bots/researcher");
    assert.equal(world.sent.length, 1);
  });

  await step("a list of tools that never comes can be asked for again", async () => {
    const { page } = await open();
    page.setDefaultTimeout(6000);
    const answer = await silent(page, undefined, "/v1/tools");
    await page.goto(origin + "/bots/new");
    await panel(page).getByRole("alert").filter({ hasText: "Tools could not be listed. It gave no answer in time." }).waitFor();
    answer();
    await panel(page).getByRole("button", { name: "Try again" }).click();
    await expect(welcome(page)).toBeEnabled();
  });

  done();
});
console.log("Add a hob: lost and refused replies, leaving mid-send, focus and drafts passed.");
