// Adding a hob: starters, your own, refusals, lost replies and focus.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { EVERY, workshopOf } from "./helpers/add-hob.mjs";
import { assertHobAccessibility, assertTapArea, shellFit, workshop } from "./workshop.mjs";

const STARTERS = [["Researcher", 3], ["Daily Brief", 2], ["Report Writer", 2], ["Watchkeeper", 3], ["Code Reviewer", 13], ["Code Engineer", 14]];

await workshop(async ({ browser, origin }) => {
  const open = workshopOf(browser, origin);
  const panel = page => page.locator(".hb-add-hob-panel");
  const card = (page, name) => page.getByRole("group", { name: "Who to add" }).getByRole("button", { name: new RegExp(`^${name}`) });

  // Each starter, chosen by keyboard, shows exactly what is sent.
  {
    const { page } = await open();
    await page.goto(origin + "/bots/new");
    await page.getByRole("heading", { level: 1, name: "Who would you like?" }).waitFor();
    assert.equal(await page.locator("h1").count(), 1);
    await page.getByText("Three live here now, with room for seven more.").waitFor();
    const pictures = page.locator(".hb-add-hob-band img");
    await expect.poll(() => pictures.evaluateAll(all => all.filter(img => img.naturalWidth > 0).length), "a starter has no picture").toBe(STARTERS.length);
    for (const [name, count] of STARTERS) {
      await card(page, name).focus();
      await page.keyboard.press("Enter");
      await expect(card(page, name)).toHaveAttribute("aria-pressed", "true");
      await expect(card(page, name)).toBeFocused();
      await expect(panel(page).getByRole("heading", { level: 2 })).toHaveText(name);
      await expect(panel(page).getByRole("button", { name: `Welcome ${name} in` })).toBeEnabled();
      if (count > 4) await expect(panel(page).getByRole("listitem")).toHaveCount(count);
      await expect(panel(page)).toContainText("Only the tools listed. Tools added later start off.");
    }
    await card(page, "Watchkeeper").click();
    await expect(panel(page)).toContainText("Read a web page, set up a watch and check the time.");
    await assertHobAccessibility(page);
  }

  for (const [name] of STARTERS) {
    const { page, world } = await open();
    await page.goto(origin + "/bots/new?" + new URLSearchParams({ starter: name }));
    await panel(page).getByRole("button", { name: `Welcome ${name} in` }).click();
    await page.waitForURL(url => url.pathname.startsWith("/bots/") && url.pathname !== "/bots/new");
    assert.equal(world.sent.length, 1);
    assert.equal(world.sent[0].display_name, name);
    assert.equal(world.sent[0].group_id, "hollow");
    assert.equal(world.sent[0].tools.length, STARTERS.find(s => s[0] === name)[1]);
    assert.ok(world.sent[0].instructions.length > 40);
    await expect(page.getByRole("textbox", { name: /^Message/ }).first()).not.toHaveValue("");
    assert.equal(world.turns, 0, "the first message was sent by itself");
    await page.close();
  }

  // Home's first run still arrives with its starter chosen.
  {
    const { page, world } = await open();
    world.tools = ["fetch_url"];
    await page.goto(origin + "/bots/new?starter=Watchkeeper");
    await expect(card(page, "Watchkeeper")).toHaveAttribute("aria-pressed", "true");
    await expect(panel(page)).toContainText("so it starts without: Set up a watch, Check the time.");
    await card(page, "Code Reviewer").click();
    await expect(panel(page).getByRole("button", { name: "Welcome Code Reviewer in" })).toBeDisabled();
    await expect(panel(page)).toContainText("Connect one of its tools first.");
    world.tools = null;
    await page.goto(origin + "/bots/new");
    await panel(page).getByRole("alert").filter({ hasText: "Tools could not be listed." }).waitFor();
    world.tools = EVERY;
    await panel(page).getByRole("button", { name: "Try again" }).click();
    await expect(panel(page).getByRole("button", { name: "Welcome Researcher in" })).toBeEnabled();
  }

  // Your own role, a long name, and drafts kept between cards.
  {
    const { page, world } = await open();
    await page.goto(origin + "/bots/new");
    await card(page, "Your own hob").click();
    const welcome = panel(page).getByRole("button", { name: /^Welcome/ });
    await expect(welcome).toBeDisabled();
    await expect(panel(page)).toContainText("Every tool this node has, except its own GitHub write tools, and tools kept for the lead.");
    const long = "Sorrel" + "l".repeat(70);
    await page.getByLabel("Name", { exact: true }).fill(long);
    assert.equal((await page.getByLabel("ID", { exact: true }).inputValue()).length, 63);
    await page.getByLabel("ID", { exact: true }).fill("Sorrel 2!");
    await expect(page.getByLabel("ID", { exact: true })).toHaveValue("sorrel2");
    await page.getByLabel("Description").fill("Keeps the garden");
    await page.getByLabel("Instructions").fill("Look after the garden.");
    await card(page, "Researcher").click();
    await card(page, "Your own hob").click();
    await expect(page.getByLabel("Instructions")).toHaveValue("Look after the garden.");
    await page.evaluate(() => window.scrollTo(0, 0));
    assert.deepEqual((await shellFit(page)).problems, []);

    // A refusal keeps the draft and the button keeps focus.
    let release;
    world.hold = new Promise(resolve => { release = resolve; });
    world.reply = "refused";
    await welcome.focus();
    await page.keyboard.press("Enter");
    await page.keyboard.press("Enter");
    const busy = panel(page).getByRole("button", { name: "Welcoming…" });
    await expect(busy).toBeFocused();
    release();
    await panel(page).getByRole("alert").filter({ hasText: "instructions are too long" }).waitFor();
    await expect(welcome).toBeFocused();
    assert.equal(world.sent.length, 1, "one press sent twice");

    // A lost reply says so, and is sent again only when asked.
    world.reply = "lost-unmade";
    await welcome.click();
    await panel(page).getByRole("alert").filter({ hasText: "did not find" }).waitFor();
    assert.equal(world.sent.length, 2);
    world.reply = "ok";
    await panel(page).getByRole("button", { name: /^Send .* again$/ }).click();
    await page.waitForURL(origin + "/bots/sorrel2");
    assert.equal(world.sent.length, 3);
    assert.equal(world.sent[2].tools, undefined);
    await page.close();
  }

  // A lost reply for a hob that landed finds it.
  {
    const { page, world } = await open();
    world.reply = "lost-made";
    await page.goto(origin + "/bots/new");
    await panel(page).getByRole("button", { name: "Welcome Researcher in" }).click();
    await page.waitForURL(origin + "/bots/researcher");
    assert.equal(world.sent.length, 1);
    await page.close();
  }

  // While it cannot look, it sends nothing.
  {
    const { page, world } = await open();
    Object.assign(world, { reply: "lost-made", look: "down" });
    await page.goto(origin + "/bots/new");
    await panel(page).getByRole("button", { name: "Welcome Researcher in" }).click();
    await panel(page).getByRole("alert").filter({ hasText: "cannot tell whether Researcher was added" }).waitFor();
    const check = panel(page).getByRole("button", { name: "Check for Researcher" });
    await check.click();
    await card(page, "Watchkeeper").click();
    await check.click();
    assert.equal(world.sent.length, 1, "sent again while unsure");
    world.look = "ok";
    await check.click();
    await page.waitForURL(origin + "/bots/researcher");
    assert.equal(world.sent.length, 1);
    await page.close();
  }

  // Leaving before the reply does not drag you back.
  {
    const { page, world } = await open();
    let release;
    world.hold = new Promise(resolve => { release = resolve; });
    await page.goto(origin + "/bots/new");
    await panel(page).getByRole("button", { name: "Welcome Researcher in" }).click();
    await page.getByRole("banner").getByRole("link", { name: "Hobs", exact: true }).click();
    await page.waitForURL(origin + "/hobs");
    release();
    await page.getByText("Researcher created").waitFor();
    assert.equal(page.url(), origin + "/hobs");
    await page.close();
  }

  // A full workshop says so before anything is typed.
  {
    const { page, world } = await open();
    world.hobs = 10;
    await page.goto(origin + "/bots/new");
    await page.getByText("Ten live here now, which is all there is room for.").waitFor();
    await panel(page).getByText("This workshop already has 10 hobs. Move or remove one before adding another.").waitFor();
    await expect(page.getByLabel("Name", { exact: true })).toBeDisabled();
    await expect(panel(page).getByRole("button", { name: /^Welcome/ })).toBeDisabled();
    await page.close();
  }

  // Narrow screens: choosing a card goes to the panel below.
  for (const [width, height] of [[390, 844], [320, 700], [768, 1024], [1024, 768], [1180, 800], [1920, 1080]]) {
    const { page } = await open({ viewport: { width, height }, hasTouch: width < 500 });
    await page.goto(origin + "/bots/new");
    await panel(page).getByRole("button", { name: "Welcome Researcher in" }).waitFor();
    assert.deepEqual((await shellFit(page)).problems, [], `at ${width}`);
    if (width < 500) {
      await card(page, "Watchkeeper").click();
      await expect(panel(page).getByRole("heading", { level: 2 })).toBeFocused();
      await expect(panel(page).getByRole("heading", { level: 2 })).toBeInViewport();
      await assertTapArea("Welcome", panel(page).getByRole("button", { name: /^Welcome/ }));
      await assertTapArea("Role and instructions", panel(page).locator("summary"));
    }
    await page.close();
  }

  // Dark and forced colours.
  for (const scheme of [{ colorScheme: "dark" }, { forcedColors: "active" }]) {
    const { page } = await open(scheme);
    await page.goto(origin + "/bots/new");
    await panel(page).getByRole("button", { name: "Welcome Researcher in" }).waitFor();
    if (scheme.colorScheme) await assertHobAccessibility(page);
    else {
      // The chosen card keeps a heavy border when colours are forced.
      await expect(card(page, "Researcher")).toHaveCSS("border-top-width", "4px");
      await expect(card(page, "Watchkeeper")).toHaveCSS("border-top-width", "1px");
    }
    await page.close();
  }
});
console.log("Add a hob: starters, own role, refused and lost replies, full workshop and focus passed.");
