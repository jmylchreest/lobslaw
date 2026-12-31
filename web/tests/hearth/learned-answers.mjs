// Learned: what is sent, and what each reply says.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { proposal, workshopOf } from "./helpers/learned.mjs";
import { assertHobAccessibility, shellFit, steps, workshop } from "./workshop.mjs";

const UNSURE = "We could not confirm your answer on “first”. It may still go through.";
const GONE = "“first” is no longer waiting. We cannot tell whether your answer settled it.";
const conflict = route => route.fulfill({ status: 409, json: { error: "proposal changed or already decided; reload before reviewing again" } });

await workshop(async ({ browser, origin }) => {
  const opener = workshopOf(browser, origin);
  const open = async (rows, options) => {
    const opened = await opener(rows, options);
    opened.page.setDefaultTimeout(5000);
    await tick(opened.page).waitFor();
    return opened;
  };
  const card = page => page.locator(".hb-learned-card");
  const tick = page => page.getByRole("checkbox", { name: "I have read the instructions and every file above." });
  const keep = page => page.getByRole("button", { name: "Good idea, keep it", exact: true });
  const refuse = page => page.getByRole("button", { name: "No thanks", exact: true });
  const again = page => page.getByRole("button", { name: "Send “Good idea, keep it” again" });
  const alert = (page, hasText) => page.getByRole("alert").filter({ hasText });
  const news = (page, hasText) => page.getByRole("status").filter({ hasText });
  const approve = async page => { await tick(page).check(); await keep(page).click(); };
  const leave = async page => {
    await page.getByRole("banner").getByRole("link", { name: "Hobs", exact: true }).click();
    await page.waitForURL(origin + "/hobs");
  };
  const back = async page => { await page.goBack(); await page.waitForURL(origin + "/learned"); };
  const held = world => { let go; world.hold = new Promise(resolve => { go = resolve; }); return () => { world.hold = undefined; go(); }; };
  const isList = r => new URL(r.url()).pathname === "/v1/learned-reviews";
  const isIdea = r => decodeURIComponent(new URL(r.url()).pathname) === "/v1/learned-reviews/skill:first";
  const { step, done } = steps(browser);

  await step("the version on screen is the one approved, not the list's", async () => {
    const { page, world } = await open([proposal("first")]);
    world.listed = [proposal("first", { revision: "9007199254740992", digest: "digest-older" })];
    await page.reload();
    await approve(page);
    await news(page, "“first”: Approval recorded.").waitFor();
    assert.deepEqual(world.decisions, [{ id: "skill:first", revision: "9007199254740993", digest: "digest-first", approve: true }]);
  });

  await step("an idea that changes while waiting is read and ticked again", async () => {
    const { page, world } = await open([proposal("first")]);
    const now = (revision, body) => { world.rows = [proposal("first", { revision, body, digest: `digest-${revision}` })]; };
    await tick(page).check();
    now("9007199254740994", "Newer steps.");
    await keep(page).click();
    await alert(page, "“first” has changed or was already decided.").waitFor();
    await card(page).getByText("Newer steps.").waitFor();
    await expect(tick(page)).not.toBeChecked();
    await tick(page).check();
    now("9007199254740995", "Newest steps.");
    await card(page).getByRole("button", { name: "Read it again" }).click();
    await card(page).getByText("Newest steps.").waitFor();
    await expect(tick(page)).not.toBeChecked();
    await approve(page);
    await news(page, "“first”: Approval recorded.").waitFor();
    assert.deepEqual(world.decisions.map(({ digest }) => digest), ["digest-first", "digest-9007199254740995"]);
  });

  await step("an answer that landed behind a server error is looked for", async () => {
    const { page, world } = await open([proposal("first")]);
    world.reply = route => { world.rows = []; return route.fulfill({ status: 502, body: "bad gateway" }); };
    await approve(page);
    await alert(page, GONE).waitFor();
    await card(page).getByText("No proposals are waiting for you.").waitFor();
  });

  await step("a server error with the list down claims nothing", async () => {
    const { page, world } = await open([proposal("first")]);
    world.reply = route => { world.rows = []; world.list = "down"; return route.fulfill({ status: 502, body: "bad gateway" }); };
    await approve(page);
    await alert(page, `${UNSURE} The server said: bad gateway.`).waitFor();
    await card(page).getByRole("alert").filter({ hasText: "reviews offline" }).waitFor();
    world.list = "ok";
    await card(page).getByRole("button", { name: "Try again" }).click();
    await alert(page, GONE).waitFor();
  });

  await step("a refused repeat never settles a first answer that was lost", async () => {
    const { page, world } = await open([proposal("first"), proposal("second")]);
    world.reply = (route, count) => {
      if (count === 1) return route.abort();
      world.rows = world.rows.filter(row => row.id !== "skill:first");
      return conflict(route);
    };
    await approve(page);
    await alert(page, UNSURE).waitFor();
    await again(page).waitFor();
    await expect(card(page)).toBeFocused();
    await expect(refuse(page)).toHaveCount(0);
    await page.evaluate(() => window.scrollTo(0, 0));
    assert.deepEqual((await shellFit(page)).problems, []);
    await assertHobAccessibility(page);
    await again(page).click();
    await alert(page, GONE).waitFor();
    assert.deepEqual(world.decisions.map(({ digest, approve }) => [digest, approve]), [["digest-first", true], ["digest-first", true]]);
  });

  await step("a lost answer is free once checked, or once the idea changes", async () => {
    const { page, world } = await open([proposal("first")]);
    world.reply = "lost-unmade";
    await approve(page);
    await again(page).waitFor();
    await expect(refuse(page)).toHaveCount(0);
    await card(page).getByRole("button", { name: "Check again" }).click();
    await news(page, "“first” is still waiting, so you can choose again.").waitFor();
    await card(page).getByText("It is still waiting. If your first answer arrives late, whichever is taken first counts.").waitFor();
    await assertHobAccessibility(page);
    await tick(page).check();
    // The page reads both again by itself; the change comes after that.
    const reread = Promise.all([page.waitForResponse(isList), page.waitForResponse(isIdea)]);
    await refuse(page).click();
    await reread;
    await page.getByRole("button", { name: "Send “No thanks” again" }).waitFor();
    assert.deepEqual(world.decisions.map(({ approve }) => approve), [true, false]);
    world.rows = [proposal("first", { revision: "9007199254740994", digest: "digest-new", body: "Newer steps." })];
    await card(page).getByRole("button", { name: "Check again" }).click();
    await alert(page, "“first” has changed since you answered. We cannot tell whether that answer counted. Read it again before choosing.").waitFor();
    await card(page).getByText("Newer steps.").waitFor();
    await expect(refuse(page)).toBeVisible();
  });

  await step("a change is said even when the idea shows it before the list", async () => {
    const { page, world } = await open([proposal("first")]);
    world.reply = "lost-unmade";
    world.listed = [proposal("first")];
    world.rows = [proposal("first", { revision: "9007199254740994", digest: "digest-new", body: "Newer steps." })];
    const listed = page.waitForResponse(isList);
    await page.route(url => isIdea({ url: () => url.href }), async route => { await listed; world.listed = undefined; await route.fallback(); });
    await approve(page);
    await alert(page, "“first” has changed since you answered. We cannot tell whether that answer counted. Read it again before choosing.").waitFor();
    await card(page).getByText("Newer steps.").waitFor();
    await expect(tick(page)).not.toBeChecked();
    await expect(refuse(page)).toBeDisabled();
  });

  await step("a slow list is waited for, not asked for again", async () => {
    const { page, world } = await open([proposal("first")]);
    world.reply = "lost-unmade";
    world.rows = [proposal("first", { revision: "9007199254740994", digest: "digest-new", body: "Newer steps." })];
    let lists = 0, release, answered = false;
    const shown = new Promise(resolve => { release = resolve; });
    await page.route(url => isList({ url: () => url.href }), async route => {
      // Any other read before the first is answered fails.
      if (++lists > 1 && !answered) return route.fulfill({ status: 503, json: { error: "reviews offline" } });
      await shown;
      await route.fallback();
    });
    await approve(page);
    await card(page).getByText("Newer steps.").waitFor();
    // Time for a second read to go out, if one would.
    await page.waitForTimeout(300);
    assert.equal(lists, 1);
    answered = true;
    release();
    await alert(page, "“first” has changed since you answered. We cannot tell whether that answer counted. Read it again before choosing.").waitFor();
    await card(page).getByText("Newer steps.").waitFor();
    await expect(refuse(page)).toBeDisabled();
  });

  await step("a list that stays behind is asked for only once more", async () => {
    const { page, world } = await open([proposal("first")]);
    world.reply = "lost-unmade";
    world.listed = [proposal("first")];
    world.rows = [proposal("first", { revision: "9007199254740994", digest: "digest-new", body: "Newer steps." })];
    let lists = 0;
    page.on("request", request => { if (isList(request)) lists++; });
    await approve(page);
    await card(page).getByText("Newer steps.").waitFor();
    await expect.poll(() => lists).toBe(2);
    await page.waitForTimeout(500);
    assert.equal(lists, 2, "the list was asked for over and over");
    await expect(refuse(page)).toBeDisabled();
  });

  await step("a result that comes while away is told there", async () => {
    const { page, world } = await open([proposal("first")]);
    const go = held(world);
    world.reply = route => { world.rows = []; return route.fulfill({ json: { message: "Approval recorded, but local skill activation failed: disk full" } }); };
    await approve(page);
    await expect(keep(page)).toHaveAttribute("aria-disabled", "true");
    await leave(page);
    go();
    await news(page, "“first”: Approval recorded, but local skill activation failed: disk full").waitFor();
  });

  await step("no opposite answer after leaving and coming back", async () => {
    const { page, world } = await open([proposal("first"), proposal("second")]);
    const go = held(world);
    await approve(page);
    await expect(keep(page)).toHaveAttribute("aria-disabled", "true");
    await leave(page);
    await back(page);
    await card(page).getByText("Sending “Good idea, keep it”…").waitFor();
    await expect(tick(page)).toBeDisabled();
    await expect(refuse(page)).toBeDisabled();
    go();
    await news(page, "“first”: Approval recorded.").waitFor();
    await card(page).getByRole("heading", { level: 2, name: "second" }).waitFor();
    assert.equal(world.decisions.length, 1);
    // Lost while away, it is still held on return.
    const gone = held(world);
    world.reply = "lost-unmade";
    await approve(page);
    await expect(keep(page)).toHaveAttribute("aria-disabled", "true");
    await leave(page);
    gone();
    await page.getByText("We could not confirm your answer on “second”. It may still go through. Open Learned to check.").waitFor();
    await back(page);
    await again(page).waitFor();
    await expect(refuse(page)).toHaveCount(0);
  });

  await step("an old list never brings back an accepted idea", async () => {
    const { page, world } = await open([proposal("first")]);
    world.reply = route => route.fulfill({ json: { message: "Approval recorded." } });
    await approve(page);
    await news(page, "“first”: Approval recorded.").waitFor();
    await card(page).getByText("No proposals are waiting for you.").waitFor();
    await card(page).getByRole("button", { name: "Check again" }).click();
    await card(page).getByText("No proposals are waiting for you.").waitFor();
    await expect(tick(page)).toHaveCount(0);
  });

  await step("a name used again is another idea", async () => {
    const second = proposal("first", { digest: "digest-second", body: "The second idea." });
    const { page, world } = await open([proposal("first")]);
    await tick(page).check();
    await refuse(page).click();
    await card(page).getByText("No proposals are waiting for you.").waitFor();
    world.rows = [second];
    await card(page).getByRole("button", { name: "Check again" }).click();
    await card(page).getByText("The second idea.").waitFor();
    await expect(tick(page)).not.toBeChecked();
    world.reply = "lost-unmade";
    await approve(page);
    await again(page).waitFor();
    world.rows = [proposal("first", { digest: "digest-third", body: "The third idea." })];
    await card(page).getByRole("button", { name: "Read it again" }).click();
    await card(page).getByText("The third idea.").waitFor();
    await expect(again(page)).toHaveCount(0);
    world.reply = "ok";
    await tick(page).check();
    await refuse(page).click();
    await news(page, "“first”: Proposal denied and archived.").waitFor();
    assert.deepEqual(world.decisions.map(({ digest }) => digest), ["digest-first", "digest-second", "digest-third"]);
  });

  await step("the warnings are counted beside the buttons and one press away", async () => {
    const body = Array.from({ length: 300 }, (_, i) => `step ${i}`).join("\n");
    for (const viewport of [{ width: 1440, height: 900 }, { width: 390, height: 844 }]) {
      const { page } = await open([proposal("first", { body, warnings: ["Some wording tries to override other instructions."], outsideContent: true })], { viewport });
      const link = card(page).getByRole("link", { name: "Read the 2 warnings before you choose" });
      await keep(page).scrollIntoViewIfNeeded();
      await expect(link).toBeInViewport();
      await link.click();
      const box = card(page).getByRole("note", { name: "Before you choose" });
      await expect(box).toBeFocused();
      await expect(box).toBeInViewport({ ratio: 1 });
      await page.close();
    }
  });

  await step("sending is said once, in a region already there", async () => {
    const { page, world } = await open([proposal("first")]);
    const go = held(world), regions = await page.getByRole("status").count();
    await approve(page);
    await expect(news(page, "Sending “Good idea, keep it”…")).toHaveCount(1);
    assert.equal(await page.getByRole("status").count(), regions, "the message came with its own region");
    assert.equal(await page.getByText("Sending “Good idea, keep it”…").count(), 1);
    go();
    await news(page, "“first”: Approval recorded.").waitFor();
  });

  done();
});
console.log("Learned answers: versions, lost, late and refused replies, and leaving part way passed.");
