// Something learned: hostile text, one proposal at a time, refusals, late and lost replies, and focus.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertTapArea, shellFit, workshop } from "./workshop.mjs";

const HOSTILE = "<img src=x onerror=alert(1)> [click me](https://evil.example) **bold** \u202egpj.exe\u200b";
const proposal = (id, over = {}) => ({ id: `skill:${id}`, name: id, author: "bot:pip", revision: "9007199254740993", digest: `digest-${id}`,
  active: false, description: `How to ${id}.`, body: `Steps for ${id}.`, files: {}, turnId: "turn-1", ...over });
const hostile = proposal("tidy", { active: true, body: `Old steps\n${"long".repeat(300)}`, files: { "gone.txt": "was here" },
  pending: { description: "A better tidy.", rationale: HOSTILE, body: `${HOSTILE}\n${"line\n".repeat(200)}the very last line`,
    files: { "b.sh": "rm -rf ./build", "a\u202etxt": HOSTILE }, turnId: "turn-2" } });

await workshop(async ({ browser, origin }) => {
  const open = async (rows, options = {}) => {
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    const world = { rows, decisions: [], reply: "ok", hold: undefined, loaded: [] };
    await page.route("**/v1/learned-reviews", route => route.fulfill({ json: { reviews: world.rows } }));
    await page.route("**/v1/learned-reviews/**", async route => {
      const parts = new URL(route.request().url()).pathname.split("/");
      const id = decodeURIComponent(parts[3]), row = world.rows.find(r => r.id === id);
      if (parts[4] !== "decide") return row ? route.fulfill({ json: row }) : route.fulfill({ status: 409, json: { error: "proposal changed or already decided; reload before reviewing again" } });
      world.decisions.push({ id, ...route.request().postDataJSON() });
      await world.hold;
      if (world.reply === "lost-unmade") return route.abort();
      if (world.reply === "elsewhere" || !row) {
        world.rows = world.rows.filter(r => r.id !== id);
        return route.fulfill({ status: 409, json: { error: "proposal changed or already decided; reload before reviewing again" } });
      }
      world.rows = world.rows.filter(r => r.id !== id);
      if (world.reply === "lost-made") return route.abort();
      return route.fulfill({ json: { message: route.request().postDataJSON().approve ? "Approval recorded." : "Proposal denied and archived." } });
    });
    await page.goto(origin + "/learned");
    return { page, world };
  };
  const card = page => page.locator(".hb-learned-card");
  const keep = page => page.getByRole("button", { name: "Good idea, keep it" });
  const refuse = page => page.getByRole("button", { name: "No thanks" });
  const tick = page => page.getByRole("checkbox", { name: "I have read the instructions and every file above." });
  const named = (page, name) => card(page).getByRole("heading", { level: 2, name, exact: true });

  // Everything a hob wrote is shown, as text.
  {
    const { page } = await open([hostile]);
    await page.getByRole("heading", { level: 1, name: "Pip has an idea" }).waitFor();
    await named(page, "tidy").waitFor();
    assert.equal(await page.locator("h1").count(), 1);
    await expect(card(page).locator("img, a")).toHaveCount(0);
    const text = await card(page).innerText();
    for (const part of ["<img src=x onerror=alert(1)>", "[click me](https://evil.example)", "**bold**", "\\u{202e}gpj.exe\\u{200b}", "the very last line", "rm -rf ./build", "was here", "a\\u{202e}txt", "(removed by this change)"]) assert.ok(text.includes(part), part);
    assert.ok(!/[\u202e\u200b]/.test(await page.locator("body").innerText()), "a hidden character reached the page");
    // Nothing is cut off inside a box.
    assert.deepEqual(await card(page).locator("pre").evaluateAll(list => list.filter(el => el.scrollHeight > el.clientHeight + 1 || el.scrollWidth > el.clientWidth + 1).length), 0);
    await card(page).getByText("Some characters here are hidden").waitFor();
    await expect(keep(page)).toBeDisabled();
    await expect(refuse(page)).toBeDisabled();
    await page.locator("summary", { hasText: "Record details" }).click();
    await card(page).getByText("digest-tidy").waitFor();
    await page.evaluate(() => window.scrollTo(0, 0));
    assert.deepEqual((await shellFit(page)).problems, []);
    await assertHobAccessibility(page);
    await page.close();
  }

  // Two in turn, by keyboard: keep one, refuse the next.
  {
    const { page, world } = await open([proposal("first"), proposal("second")]);
    await named(page, "first").waitFor();
    await card(page).getByText("Proposal 1 of 2").waitFor();
    await tick(page).focus();
    await page.keyboard.press("Space");
    await keep(page).focus();
    await page.keyboard.press("Enter");
    await page.getByRole("status").filter({ hasText: "first: Approval recorded." }).waitFor();
    await named(page, "second").waitFor();
    await expect(card(page)).toBeFocused();
    await expect(tick(page)).not.toBeChecked();
    await tick(page).check();
    await refuse(page).click();
    await page.getByRole("status").filter({ hasText: "second: Proposal denied and archived." }).waitFor();
    await page.getByRole("heading", { level: 1, name: "No ideas waiting" }).waitFor();
    await expect(card(page)).toBeFocused();
    assert.deepEqual(world.decisions, [
      { id: "skill:first", revision: "9007199254740993", digest: "digest-first", approve: true },
      { id: "skill:second", revision: "9007199254740993", digest: "digest-second", approve: false },
    ]);
    await card(page).getByRole("button", { name: "Check again" }).click();
    await page.close();
  }

  // A late answer is named and never lands on the one now on screen.
  {
    const { page, world } = await open([proposal("first"), proposal("second"), proposal("third")]);
    let release;
    world.hold = new Promise(resolve => { release = resolve; });
    await named(page, "first").waitFor();
    await tick(page).check();
    await keep(page).click();
    await expect(keep(page)).toHaveAttribute("aria-disabled", "true");
    await keep(page).click({ force: true });
    await expect(page.getByRole("status").filter({ hasText: "Approval" })).toHaveCount(0);
    const next = card(page).getByRole("button", { name: "Next" });
    await next.click();
    await next.click();
    await named(page, "third").waitFor();
    await tick(page).check();
    release();
    await page.getByRole("status").filter({ hasText: "first: Approval recorded." }).waitFor();
    await card(page).getByText("Proposal 2 of 2").waitFor();
    await named(page, "third").waitFor();
    await expect(tick(page)).toBeChecked();
    assert.equal(world.decisions.length, 1);
    await page.close();
  }

  // Decided somewhere else.
  {
    const { page, world } = await open([proposal("first"), proposal("second")]);
    await named(page, "first").waitFor();
    world.reply = "elsewhere";
    await tick(page).check();
    await keep(page).click();
    await page.getByRole("alert").filter({ hasText: "first was not decided. proposal changed or already decided" }).waitFor();
    await named(page, "second").waitFor();
    await expect(card(page)).toBeFocused();
    await expect(tick(page)).not.toBeChecked();
    world.rows = [proposal("third")];
    await card(page).getByRole("button", { name: "Read it again" }).click();
    await named(page, "third").waitFor();
    await page.close();
  }

  // A lost reply says what is known and never sends again.
  for (const [reply, said] of [["lost-unmade", "first is still waiting"], ["lost-made", "first is no longer waiting"]]) {
    const { page, world } = await open([proposal("first"), proposal("second")]);
    await named(page, "first").waitFor();
    world.reply = reply;
    await tick(page).check();
    await keep(page).click();
    await page.getByRole("alert").filter({ hasText: said }).waitFor();
    await expect(tick(page)).not.toBeChecked();
    assert.equal(world.decisions.length, 1);
    await page.close();
  }

  // Long names, narrow screens, dark and forced colours.
  for (const [width, height, options] of [[390, 844, { hasTouch: true }], [320, 700, { hasTouch: true }], [768, 1024, {}], [1024, 768, { colorScheme: "dark" }], [1180, 800, { forcedColors: "active" }], [1920, 1080, {}]]) {
    const long = "n".repeat(160);
    const { page } = await open([{ ...hostile, name: long, description: "d".repeat(400), pending: { ...hostile.pending, description: "d".repeat(400), files: { [long]: long.repeat(4) } } }, proposal("two")], { viewport: { width, height }, ...options });
    await keep(page).waitFor();
    await page.evaluate(() => window.scrollTo(0, 0));
    assert.deepEqual((await shellFit(page)).problems, [], `at ${width}`);
    if (options.colorScheme) await assertHobAccessibility(page);
    if (width < 500) {
      await assertTapArea("keep", keep(page));
      await assertTapArea("refuse", refuse(page));
      await assertTapArea("tick", page.locator(".hb-learned-choose label"));
    }
    await page.close();
  }

  // Nothing waiting, and a service that is refused.
  {
    const { page } = await open([]);
    await page.getByText("No proposals are waiting for you.").waitFor();
    await page.unroute("**/v1/learned-reviews");
    await page.route("**/v1/learned-reviews", route => route.fulfill({ status: 403, json: { error: "not authorised to review learned skills" } }));
    await page.getByRole("button", { name: "Check again" }).click();
    await page.getByRole("alert").filter({ hasText: "not authorised to review learned skills" }).waitFor();
    await page.close();
  }
});
console.log("Something learned: hostile text, two in turn, late, lost and elsewhere replies, and focus passed.");
