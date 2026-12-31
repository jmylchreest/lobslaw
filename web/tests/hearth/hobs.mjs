// The Hobs page and the page about one hob.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertTapArea, shellFit, workshop } from "./workshop.mjs";
import { fakeRoster, hobs } from "./helpers/hobs-roster.mjs";

await workshop(async ({ browser, origin }) => {
  const open = async (options, path = "/hobs", viewport = { width: 1440, height: 950 }) => {
    const page = await browser.newPage({ viewport, serviceWorkers: "block", timezoneId: "UTC" });
    const fake = await fakeRoster(page, options);
    await page.goto(origin + path);
    await page.locator("h1").waitFor();
    return { page, fake };
  };
  const cards = page => page.locator(".hb-hob-card");
  const pictures = page => page.locator(".hb-hob-art").evaluateAll(all => all.map(art => art.innerHTML));
  const fits = page => page.evaluate(() => document.documentElement.scrollWidth - innerWidth);

  // One, three and ten hobs, each with a painting of its own.
  for (const [count, title] of [[0, "No hobs live here yet"], [1, "One hob lives here"], [3, "Three hobs live here"], [10, "Ten hobs live here"]]) {
    const { page } = await open({ bots: hobs(count) });
    await expect(page.getByRole("heading", { level: 1 })).toHaveText(title);
    await expect(cards(page)).toHaveCount(count);
    assert.equal(new Set(await pictures(page)).size, count);
    assert.equal(await page.locator("h1").count(), 1);
    await expect(page.getByRole("link", { name: "Add a hob" })).toHaveAttribute("href", "/bots/new");
    for (const width of [1920, 1440, 1180, 1024, 768, 390, 320]) {
      await page.setViewportSize({ width, height: 900 });
      assert.ok(await fits(page) <= 0, `${count} hobs scroll sideways at ${width}`);
    }
    await page.close();
  }
  {
    const { page } = await open({ bots: hobs(10) });
    for (const image of await page.locator(".hb-hob-card img").all()) {
      await image.scrollIntoViewIfNeeded();
      await expect.poll(() => image.evaluate(i => i.complete && i.naturalWidth > 0)).toBe(true);
    }
    await expect(page.getByRole("link", { name: "Hobs", exact: true }).first()).toHaveAttribute("aria-current", "page");
    await assertHobAccessibility(page);
    await page.close();
  }

  // Two workshops: nothing from one shows in the other, and paintings start again.
  {
    const groups = [{ id: "hollow", name: "Hollow Lane workshop", is_default: true }, { id: "mill", name: "Mill workshop" }];
    const other = { ...hobs(1, "mill")[0], id: "rook", display_name: "Rook" };
    const { page } = await open({ bots: [...hobs(3), other], groups });
    await expect(cards(page)).toHaveCount(3);
    await page.getByRole("combobox", { name: /workshop/i }).selectOption("mill");
    await expect(cards(page)).toHaveCount(1);
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("One hob lives here");
    await expect(page.locator("#hob-rook")).toBeVisible();
    await page.close();
  }

  // A long name with no spaces stays inside its card and page.
  {
    const long = "Bartholomewthebrieferandsorterofeverythingthatarrivesonamonday";
    const bots = hobs(3); bots[1].display_name = long; bots[1].description = long;
    const { page } = await open({ bots });
    for (const width of [1440, 1024, 390, 320]) {
      await page.setViewportSize({ width, height: 900 });
      assert.ok(await fits(page) <= 0, `long name scrolls at ${width}`);
    }
    await page.goto(origin + "/hobs/fern");
    await expect(page.getByRole("heading", { level: 1 })).toHaveText(long);
    for (const width of [1440, 1024, 390, 320]) {
      await page.setViewportSize({ width, height: 900 });
      assert.ok(await fits(page) <= 0, `long name scrolls its page at ${width}`);
    }
    await page.close();
  }

  // Talk and Tools and notes, then Give a job from the hob's page.
  {
    const { page } = await open({});
    await page.getByRole("link", { name: "Tools and notes for Fern" }).click();
    await expect(page).toHaveURL(origin + "/hobs/fern");
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("Fern");
    await expect(page.locator(".hb-chat-panel")).toContainText("Fern");
    await page.getByRole("button", { name: "Give a job", exact: true }).click();
    await expect(page).toHaveURL(origin + "/jobs/new");
    await expect(page.getByRole("radio", { name: "Fern", exact: true })).toBeChecked();
    await page.goBack();
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("Fern");
    await assertHobAccessibility(page);

    await page.getByRole("textbox", { name: "Standing notes" }).fill("We buy in pounds.");
    await page.getByRole("button", { name: "Save notes" }).click();
    await expect(page.getByText("Notes for Fern saved")).toBeVisible();
    await page.reload();
    await expect(page.getByRole("textbox", { name: "Standing notes" })).toHaveValue("We buy in pounds.");
    await expect(page.getByRole("link", { name: "Watch for a change" })).toHaveAttribute("href", "/schedules/monitor?bot=fern");
    await page.close();
  }

  // Rest shows before the server answers; focus stays on the button.
  {
    const { page, fake } = await open({}, "/hobs/fern");
    let release; fake.hold = new Promise(r => { release = r; });
    const rest = page.getByRole("button", { name: "Rest for now" });
    await rest.focus();
    await page.keyboard.press("Enter");
    const about = page.getByRole("region", { name: "Fern now" });
    await expect(about.locator(".hb-now")).toContainText("Resting");
    const wake = page.getByRole("button", { name: "Wake up" });
    await expect(wake).toBeFocused();
    await expect(wake).toHaveAttribute("aria-disabled", "true");
    await page.keyboard.press("Enter");
    assert.equal(fake.writes.length, 1, "a second press was sent");
    release();
    await expect(page.locator(".hb-receipt", { hasText: "Fern is resting" })).toBeVisible();
    assert.deepEqual(fake.writes[0].body, { revision: 1, enabled: false });
    fake.hold = undefined;
    await wake.click();
    await expect(page.getByText("Fern is back at work")).toBeVisible();
    assert.deepEqual(fake.writes[1].body, { revision: 2, enabled: true });

    // A refusal puts it back and says why.
    fake.refuse = "Someone else changed Fern.";
    await page.getByRole("button", { name: "Rest for now" }).click();
    await expect(page.getByText("Fern is still at work. They had changed meanwhile, so try again.")).toBeVisible();
    await expect(page.getByRole("button", { name: "Rest for now" })).toBeFocused();
    await expect(about).not.toContainText("Resting, Fern takes no new work; ");
    await expect(about.locator(".hb-now")).not.toContainText("Resting");
    await page.close();
  }

  // Tools: a plain list, changed only in the editor.
  {
    const { page, fake } = await open({}, "/hobs/fern");
    const may = page.getByRole("region", { name: "What Fern may do" });
    await expect(may).toContainText("Every tool this node has, except its own GitHub write tools");
    await expect(may.getByRole("listitem").first()).toContainText("Search the web");
    await expect(may.getByRole("switch")).toHaveCount(0);
    await expect(may).not.toContainText("Merge a pull request");
    await expect(may).not.toContainText("Memory save");
    await expect(may.getByRole("listitem")).toHaveCount(9);
    assert.equal(fake.writes.length, 0);
    await may.getByRole("link", { name: "Change what Fern may do" }).click();
    await expect(page).toHaveURL(origin + "/bots/fern?settings");
    await expect(page.getByRole("combobox", { name: "Tools", exact: true })).toBeVisible();
    await page.close();
  }
  // The lead's editor opens too, on a phone as well.
  {
    const { page } = await open({}, "/hobs/bracken", { width: 390, height: 844 });
    await page.getByRole("link", { name: "Change what Bracken may do" }).click();
    await expect(page.getByRole("combobox", { name: "Tools", exact: true })).toBeVisible();
    await page.close();
  }

  // Delete: warned first, keyboard focus kept, refusal undone.
  {
    const { page, fake } = await open({}, "/hobs/fern");
    const ask = page.getByRole("button", { name: "Delete hob…" });
    await ask.focus();
    await page.keyboard.press("Enter");
    const keep = page.getByRole("button", { name: "Keep", exact: true });
    await expect(keep).toBeFocused();
    const group = page.getByRole("group", { name: "Delete Fern" });
    await expect(group).toContainText("2 queued jobs and 1 schedule will be cancelled.");
    await expect(group).toContainText("1 job already under way is left to finish.");
    await page.keyboard.press("Enter");
    await expect(ask).toBeFocused();
    assert.equal(fake.writes.length, 0);

    fake.refuse = "revision conflict: Fern still holds work.";
    await ask.click();
    await page.getByRole("button", { name: "Delete hob", exact: true }).click();
    await expect(page.getByText(/Fern was not deleted\. .*still holds work/)).toBeVisible();
    await expect(page).toHaveURL(origin + "/hobs");
    await expect(cards(page)).toHaveCount(3);

    fake.refuse = "";
    await page.getByRole("link", { name: "Tools and notes for Fern" }).click();
    let release; fake.hold = new Promise(r => { release = r; });
    await page.getByRole("button", { name: "Delete hob…" }).click();
    const confirm = page.getByRole("button", { name: "Delete hob", exact: true });
    await expect(confirm).toBeEnabled();
    await confirm.focus();
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(origin + "/hobs");
    await expect(cards(page)).toHaveCount(2);
    await expect.poll(() => page.evaluate(() => document.activeElement?.id)).toBe("hearth-main");
    release();
    await expect(page.getByText("Fern deleted")).toBeVisible();

    // A deleted hob's address says so.
    await page.goto(origin + "/hobs/fern");
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("No hob here");
    await page.getByRole("link", { name: "All hobs" }).click();
    await expect(page).toHaveURL(origin + "/hobs");
    await page.close();
  }

  // The lead cannot be deleted while leading.
  {
    const { page } = await open({}, "/hobs/bracken");
    await expect(page.getByText(/Bracken leads Hollow Lane workshop/)).toBeVisible();
    await expect(page.getByRole("button", { name: "Delete hob…" })).toHaveCount(0);
    await page.close();
  }

  // Phones: compact cards, 44px taps, no panel, Talk on the hob's page.
  {
    const context = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, serviceWorkers: "block", timezoneId: "UTC" });
    const page = await context.newPage();
    await fakeRoster(page);
    await page.goto(origin + "/hobs");
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("Hobs");
    await assertTapArea("Add a hob", page.getByRole("link", { name: "Add a hob" }));
    await expect(page.getByRole("link", { name: "Talk to Fern" })).toBeHidden();
    // The whole card opens the hob.
    await cards(page).filter({ hasText: "Fern" }).locator("img").click({ force: true });
    await expect(page).toHaveURL(origin + "/hobs/fern");
    for (const name of ["Talk to Fern", "All hobs"]) await assertTapArea(name, page.getByRole("link", { name }));
    for (const name of ["Give a job", "Rest for now", "Save notes", "Delete hob…"]) await assertTapArea(name, page.getByRole("button", { name }));
    assert.ok(await fits(page) <= 0);
    await assertHobAccessibility(page);
    await context.close();
  }
});
