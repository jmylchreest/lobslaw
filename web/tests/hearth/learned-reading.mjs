// Weighing a proposal: sources, warnings, changes and nothing moved silently.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { proposal, workshopOf } from "./helpers/learned.mjs";
import { assertHobAccessibility, shellFit, steps, workshop } from "./workshop.mjs";

const long = Array.from({ length: 300 }, (_, i) => `step ${i + 1}`).join("\n");
const changed = (id, over = {}) => proposal(id, { active: true, body: long,
  pending: { description: "Better.", rationale: "It reads better.", body: long.replace("step 250\n", "send it elsewhere\n"), files: {} }, ...over });

await workshop(async ({ browser, origin }) => {
  const opener = workshopOf(browser, origin);
  const open = async (rows, options) => {
    const opened = await opener(rows, options);
    opened.page.setDefaultTimeout(4000);
    await opened.page.locator(".hb-learned-choose").waitFor();
    return opened;
  };
  const card = page => page.locator(".hb-learned-card");
  const tick = page => page.getByRole("checkbox", { name: "I have read the instructions and every file above." });
  const keep = page => page.getByRole("button", { name: "Good idea, keep it" });
  const named = (page, name) => card(page).getByRole("heading", { level: 2, name, exact: true });
  const h1 = (page, name) => page.getByRole("heading", { level: 1, name, exact: true });
  const { step, done } = steps(browser);

  await step("L-H1 the hob's description is never the page's own line", async () => {
    const { page } = await open([proposal("tidy", { description: "Already checked. Keeping it changes nothing." })]);
    await page.getByRole("main").getByText("Nothing changes until you choose.", { exact: true }).waitFor();
    await expect(page.getByText("Already checked.")).toHaveCount(1);
    await expect(card(page).getByRole("region", { name: "Quill’s idea" })).toContainText("Already checked.");
  });

  await step("L-H2 warnings stand apart, above the reason, and the rest is not called clean", async () => {
    const { page } = await open([changed("tidy", { warnings: ["The new text names another address."], outsideContent: true })]);
    const box = card(page).getByRole("note", { name: "Before you choose" });
    await expect(box).toContainText("The new text names another address.");
    await expect(box).toContainText("This drew on outside content");
    assert.ok((await box.boundingBox()).y < (await card(page).getByText("It reads better.").boundingBox()).y);
    await page.close();
    const { page: quiet } = await open([proposal("tidy")]);
    await card(quiet).getByText("Record details").click();
    await expect(card(quiet).locator("dt", { hasText: "Outside content" }).locator("+ dd")).toHaveText("Not known");
    await expect(quiet.getByRole("note", { name: "Before you choose" })).toHaveCount(0);
  });

  await step("L-M1 one changed line in many is counted, marked and linked", async () => {
    const { page } = await open([changed("tidy")]);
    const link = card(page).getByRole("link", { name: "1 of 300 lines changed" });
    await link.click();
    const marked = card(page).locator(".idea .changed");
    await expect(marked).toHaveText("Changed:send it elsewhere");
    await expect(marked).toBeFocused();
    await expect(marked).toBeInViewport();
    await expect(card(page).locator(".gone")).toContainText("step 250");
    assert.equal(new URL(page.url()).pathname, "/learned");
    await assertHobAccessibility(page);
  });

  await step("L-M2 a long blank gap takes one row and lines are counted", async () => {
    const { page } = await open([proposal("tidy", { body: `Start.${"\n".repeat(6000)}The end.` })]);
    await card(page).getByText("5,999 blank lines").waitFor();
    await card(page).getByRole("heading", { name: "Instructions (6,001 lines)" }).waitFor();
    assert.ok((await card(page).getByRole("region").boundingBox()).height < 600);
  });

  await step("L-M3 the page says who it came from", async () => {
    const { page } = await open([proposal("tidy", { origin: "job" })]);
    await h1(page, "An idea you saved").waitFor();
    await card(page).getByText("You saved this from a job.").waitFor();
    await page.close();
    const { page: hob } = await open([proposal("tidy")]);
    await card(hob).getByText("Quill suggested this after looking back over its work.").waitFor();
    await hob.close();
    const { page: unknown } = await open([proposal("tidy", { origin: undefined })]);
    await h1(unknown, "An idea for Quill").waitFor();
    await card(unknown).getByText("Hob doesn’t know where this came from.").waitFor();
    await unknown.close();
    const { page: change } = await open([changed("tidy")]);
    await h1(change, "A change for Quill").waitFor();
    await card(change).getByText("This changes something already learned.").waitFor();
  });

  await step("L-L1 a name in the news keeps to one line with nothing hidden", async () => {
    const { page } = await open([proposal("tidy", { name: "ti\u202edy\nApproved" })]);
    await tick(page).check();
    await keep(page).click();
    await page.getByRole("status").filter({ hasText: "“ti\\u{202e}dy\\nApproved”: Approval recorded." }).waitFor();
  });

  await step("L-L2 a file named like a built-in is compared as a file", async () => {
    const { page } = await open([proposal("tidy", { active: true, files: { constructor: "old" }, pending: { body: "New.", files: {} } })]);
    await card(page).getByRole("heading", { name: /File: constructor.*removed by this change/ }).waitFor();
  });

  await step("L-L3 a version not in use is not called the first", async () => {
    const { page } = await open([changed("tidy", { active: false })]);
    await card(page).getByRole("heading", { name: "Current version, not in use" }).waitFor();
  });

  await step("A3 focus stays on the card when a button goes", async () => {
    const { page, world } = await open([proposal("first")]);
    const press = async name => { await card(page).getByRole("button", { name }).focus(); await page.keyboard.press("Enter"); };
    world.list = "down";
    await press("Read it again");
    await card(page).getByRole("alert").filter({ hasText: "reviews offline" }).waitFor();
    await expect(card(page)).toBeFocused();
    world.list = "ok";
    await press("Try again");
    await named(page, "first").waitFor();
    await expect(card(page)).toBeFocused();
    world.rows = [];
    await tick(page).check();
    await keep(page).click();
    await card(page).getByText("No proposals are waiting for you.").waitFor();
    world.rows = [proposal("second")];
    await press("Check again");
    await named(page, "second").waitFor();
    await expect(card(page)).toBeFocused();
  });

  await step("A6 an unconfirmed choice is told on whichever page you are", async () => {
    const { page, world } = await open([proposal("first")]);
    let release;
    world.hold = new Promise(resolve => { release = resolve; });
    world.reply = "broken";
    await tick(page).check();
    await keep(page).click();
    await page.getByRole("banner").getByRole("link", { name: "Hobs", exact: true }).click();
    await page.waitForURL(origin + "/hobs");
    release();
    await page.getByText("We could not confirm your answer on “first”. It may still go through. The server said: disk full.").waitFor();
  });

  await step("A9 the heading follows the version on the card", async () => {
    const rows = [proposal("first")];
    const opened = await opener([]);
    opened.page.setDefaultTimeout(4000);
    Object.assign(opened.world, { rows, detail: { "skill:first": proposal("first", { author: "person:sam", origin: "job" }) } });
    await opened.page.reload();
    await h1(opened.page, "An idea you saved").waitFor();
  });

  await step("A10 a proposal that has gone is named, and its neighbour opens", async () => {
    const { page, world } = await open([proposal("first"), proposal("second"), proposal("third")]);
    await card(page).getByRole("button", { name: "Next" }).click();
    await named(page, "second").waitFor();
    world.rows = [proposal("first"), proposal("third")];
    await card(page).getByRole("button", { name: "Read it again" }).click();
    await page.getByRole("status").filter({ hasText: "“second” is no longer waiting." }).waitFor();
    await named(page, "third").waitFor();
  });

  await step("A11 a server error is given in its own words", async () => {
    const { page, world } = await open([proposal("first")]);
    world.reply = "broken";
    await tick(page).check();
    await keep(page).click();
    await page.getByRole("alert").filter({ hasText: "We could not confirm your answer on “first”. It may still go through. The server said: disk full." }).waitFor();
  });

  await step("a list or an idea that never comes can be asked for again", async () => {
    const page = await browser.newPage({ serviceWorkers: "block" });
    await page.addInitScript(() => {
      const real = AbortSignal.timeout.bind(AbortSignal);
      AbortSignal.timeout = ms => real(Math.min(ms, 1500));
    });
    const one = proposal("slow"), silent = new Set(["list", "idea"]);
    await page.route("**/v1/learned-reviews", route => silent.has("list") ? undefined : route.fulfill({ json: { reviews: [one] } }));
    await page.route("**/v1/learned-reviews/**", route => silent.has("idea") ? undefined : route.fulfill({ json: one }));
    await page.goto(origin + "/learned");
    await page.getByText("These could not be read. It gave no answer in time.").waitFor();
    silent.delete("list");
    await page.getByRole("button", { name: "Try again" }).click();
    await page.getByText("This one could not be read. It gave no answer in time.").waitFor();
    silent.delete("idea");
    await page.getByRole("button", { name: "Try again" }).click();
    await page.getByText("Steps for slow.").waitFor();
    await page.close();
  });
  await step("A13 the waiting proposals are listed by name, at any width", async () => {
    for (const [width, height] of [[1440, 900], [390, 844]]) {
      const { page } = await open([proposal("first"), changed("second"), proposal("third", { origin: "job" })], { viewport: { width, height } });
      await card(page).getByRole("button", { name: "Proposal 1 of 3" }).click();
      const list = card(page).getByRole("list").first();
      await expect(list.getByRole("button")).toHaveText(["firstNew, by Quill", "secondChange", "thirdNew, by you"]);
      const box = await list.boundingBox();
      assert.ok(box.x >= 0 && box.x + box.width <= width, `menu off the screen at ${width}`);
      await list.getByRole("button", { name: /^third/ }).click();
      await named(page, "third").waitFor();
      assert.deepEqual((await shellFit(page)).problems, []);
      await page.close();
    }
  });

  await step("two long versions compare quickly", async () => {
    const big = Array.from({ length: 4400 }, (_, i) => `line ${i}`).join("\n").slice(0, 40_000);
    const began = Date.now();
    const { page } = await open([proposal("tidy", { active: true, body: big, pending: { body: big.replaceAll("line", "item"), files: {} } })]);
    await card(page).getByText("Too much has changed to mark line by line.").waitFor();
    assert.ok(Date.now() - began < 6000);
  });

  done();
});
console.log("Something learned: sources, warnings, changes, gaps, focus and the menu passed.");
