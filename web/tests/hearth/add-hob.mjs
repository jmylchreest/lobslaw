// Adding a hob: each starter, your own, refused and lost replies, a full workshop and focus.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertTapArea, shellFit, workshop } from "./workshop.mjs";

const EVERY = ["web_search", "fetch_url", "current_time", "watch_create", "inbox_list", "read_file", "post_hob_delivery",
  "github_repos", "github_pull_requests", "github_pull_request", "github_pull_request_diff", "github_file", "github_check_runs",
  "github_combined_status", "github_pull_request_commits", "github_pull_request_reviews", "github_pull_request_comments",
  "github_compare", "github_comment", "github_review", "github_create_branch", "github_commit", "github_open_pull_request"];
const STARTERS = [["Researcher", 3], ["Daily Brief", 2], ["Report Writer", 2], ["Watchkeeper", 3], ["Code Reviewer", 13], ["Code Engineer", 14]];

await workshop(async ({ browser, origin }) => {
  // A workshop whose hobs, tools and replies each step decides.
  const open = async (options = {}) => {
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    const world = { tools: EVERY, hobs: 3, made: [], sent: [], reply: "ok", look: "ok", hold: undefined, turns: 0 };
    await page.route("**/v1/tools", route => world.tools
      ? route.fulfill({ json: { tools: world.tools.map(name => ({ name })) } })
      : route.fulfill({ status: 503, json: { error: "tools offline" } }));
    await page.route("**/v1/groups", route => route.fulfill({ json: { groups: [{ id: "hollow", name: "Hollow Lane workshop", is_default: true, bots: world.hobs + world.made.length, revision: 1 }] } }));
    await page.route("**/v1/bots", async route => {
      if (route.request().method() === "POST") {
        const body = route.request().postDataJSON();
        world.sent.push(body);
        await world.hold;
        const hob = { ...body, enabled: true, revision: "1", tools: body.tools ?? [], may_message: [] };
        if (world.reply === "refused") return route.fulfill({ status: 400, json: { error: "instructions are too long" } });
        if (world.reply === "lost-unmade") return route.abort();
        world.made.push(hob);
        if (world.reply === "lost-made") return route.abort();
        return route.fulfill({ json: hob });
      }
      // A page closing mid-read is not a fault.
      try {
        const response = await route.fetch(), payload = await response.json();
        await route.fulfill({ response, json: { bots: [...payload.bots, ...world.made] } });
      } catch (error) { if (!/disposed|closed/i.test(String(error))) throw error; }
    });
    await page.route("**/v1/bots/*", route => {
      if (world.look === "down") return route.abort();
      const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-1));
      const hob = world.made.find(bot => bot.id === id);
      return hob ? route.fulfill({ json: hob }) : route.fulfill({ status: 404, json: { error: "not found" } });
    });
    await page.route("**/v1/chat-turns**", route => {
      if (route.request().method() === "POST") world.turns++;
      return route.continue();
    });
    return { page, world };
  };
  const panel = page => page.locator(".hb-add-hob-panel");
  const card = (page, name) => page.getByRole("group", { name: "Who to add" }).getByRole("button", { name: new RegExp(`^${name}`) });

  // Each starter, chosen by keyboard, shows exactly what is sent.
  {
    const { page } = await open();
    await page.goto(origin + "/bots/new");
    await page.getByRole("heading", { level: 1, name: "Who would you like?" }).waitFor();
    assert.equal(await page.locator("h1").count(), 1);
    await page.getByText("Three live here now, with room for seven more.").waitFor();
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

  // Your own role, a long name, and switching cards keeps what was typed.
  {
    const { page, world } = await open();
    await page.goto(origin + "/bots/new");
    await card(page, "Your own hob").click();
    const welcome = panel(page).getByRole("button", { name: /^Welcome/ });
    await expect(welcome).toBeDisabled();
    await expect(panel(page)).toContainText("The usual tools. Change one on its page and tools added later start off.");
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

    // A lost reply for a hob that was not made says so and sends only when asked.
    world.reply = "lost-unmade";
    await welcome.click();
    await panel(page).getByRole("alert").filter({ hasText: "is not there" }).waitFor();
    assert.equal(world.sent.length, 2);
    world.reply = "ok";
    await panel(page).getByRole("button", { name: /^Send .* again$/ }).click();
    await page.waitForURL(origin + "/bots/sorrel2");
    assert.equal(world.sent.length, 3);
    assert.equal(world.sent[2].tools, undefined);
    await page.close();
  }

  // A lost reply for a hob that was made finds it and does not send again.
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

  // Narrow screens: the panel follows the cards, and choosing one goes to it.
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
    await page.close();
  }
});
console.log("Add a hob: starters, own role, refused and lost replies, full workshop and focus passed.");
