// Light and dark, the scenery's settings and contrast.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  // Appearance: System follows the device until the reader picks Light or Dark, which this browser keeps for every tab.
  const themed = await browser.newContext({ viewport: { width: 1440, height: 950 }, colorScheme: "light", serviceWorkers: "block", timezoneId: "UTC" });
  const watchPage = async () => {
    const opened = await themed.newPage();
    return opened;
  };
  const settingsTab = await watchPage(), chatTab = await watchPage();
  await settingsTab.goto(origin + "/settings/delivery");
  await settingsTab.getByRole("heading", { name: "Settings", exact: true }).waitFor();
  await chatTab.goto(origin);
  await chatTab.getByRole("heading", { name: "Bracken", exact: true }).waitFor();
  const appearance = settingsTab.getByRole("group", { name: "Appearance", exact: true });
  await expect(appearance).toHaveAccessibleDescription("System follows this device. Saved in this browser.");
  const themeChoice = name => appearance.getByRole("radio", { name, exact: true });
  assert.ok(await themeChoice("System").isChecked());
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "light");
  const wordmark = chatTab.getByRole("link", { name: "Hob home", exact: true });
  assert.ok(await wordmark.locator("img").isVisible(), "light theme lost the drawn wordmark");
  // On System, a device switch applies at once.
  await settingsTab.emulateMedia({ colorScheme: "dark" });
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "dark");
  assert.equal(await settingsTab.locator(".hb").evaluate(el => getComputedStyle(el).colorScheme), "dark");
  await settingsTab.emulateMedia({ colorScheme: "light" });
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "light");
  // A choice applies without a reload, is saved and reaches the other tab, which reports itself hidden so only the storage event can bring it.
  await settingsTab.evaluate(() => { window.themeUnreloaded = true; });
  await chatTab.evaluate(() => Object.defineProperty(document, "hidden", { configurable: true, get: () => true }));
  await themeChoice("Dark").check();
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "dark");
  assert.equal(await settingsTab.evaluate(() => window.themeUnreloaded), true, "choosing Dark reloaded the page");
  assert.equal(await settingsTab.evaluate(() => localStorage.getItem("hob-theme")), "dark");
  await expect(chatTab.locator(".hb")).toHaveAttribute("data-theme", "dark", { timeout: 2000 });
  await chatTab.evaluate(() => delete document.hidden);
  // Dark shows the drawn wordmark lightened, behind the same single home link.
  await expect(wordmark.locator("img")).toBeVisible();
  assert.match(await wordmark.locator("img").evaluate(img => getComputedStyle(img).filter), /invert/, "dark theme kept the dark wordmark ink");
  assert.equal(await chatTab.getByRole("link", { name: "Hob home", exact: true }).count(), 1);
  await themeChoice("Dark").focus();
  await settingsTab.keyboard.press("ArrowLeft");
  assert.ok(await themeChoice("Light").isChecked());
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "light");
  await themeChoice("Dark").check();
  await settingsTab.reload();
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "dark");
  assert.ok(await themeChoice("Dark").isChecked(), "Dark did not survive a reload on a light device");
  // A stored Light holds on a dark device too.
  await settingsTab.emulateMedia({ colorScheme: "dark" });
  await themeChoice("Light").check();
  await settingsTab.reload();
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "light");
  assert.ok(await themeChoice("Light").isChecked(), "Light did not survive a reload on a dark device");
  await themeChoice("Dark").check();
  await settingsTab.emulateMedia({ colorScheme: "light" });
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "dark");
  const luminance = color => color.match(/[\d.]+/g).slice(0, 3).map(Number).map(c => c / 255).map(c => c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4).reduce((sum, c, i) => sum + c * [0.2126, 0.7152, 0.0722][i], 0);
  const contrast = (a, b) => { const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x); return (hi + 0.05) / (lo + 0.05); };
  // Dark meets the same text, contrast and focus checks as light, on wide and phone layouts.
  for (const [width, height, phone] of [[1440, 950, false], [390, 844, true]]) {
    await chatTab.setViewportSize({ width, height });
    for (const path of ["/", "/inbox", "/settings/delivery"]) {
      await chatTab.goto(origin + path);
      await chatTab.locator(".hb-top").waitFor({ state: phone ? "visible" : "detached" });
      await chatTab.locator('.hb[data-theme="dark"] main h1').first().waitFor();
      assert.ok(luminance(await chatTab.locator(".hb").evaluate(el => getComputedStyle(el).backgroundColor)) < 0.02, `${path} is not painted dark at ${width}px`);
      if (path === "/" && !phone) {
        // The Today column, loaded, in dark.
        const darkToday = chatTab.getByRole("complementary", { name: "Today", exact: true });
        await darkToday.getByRole("status").getByText(/checked at/).waitFor();
        await expect(darkToday.locator('[aria-busy="true"]')).toHaveCount(0);
      }
      await assertHobAccessibility(chatTab);
    }
    // A hovered primary button keeps its text readable and still changes colour.
    const save = chatTab.getByRole("button", { name: "Play sample sound", exact: true });
    const paint = () => save.evaluate(async el => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      await Promise.all(el.getAnimations().map(animation => animation.finished.catch(() => {})));
      const style = getComputedStyle(el);
      return { background: style.backgroundColor, text: style.color };
    });
    const resting = await paint();
    await save.hover();
    const hovered = await paint();
    assert.notEqual(hovered.background, resting.background, `hovering Play sample sound changed nothing at ${width}px`);
    assert.ok(contrast(hovered.text, hovered.background) >= 4.5, `hovered Play sample sound reads at ${contrast(hovered.text, hovered.background).toFixed(2)}:1 at ${width}px`);
    await chatTab.mouse.move(0, 0);
  }
  const signInTab = await watchPage();
  await signInTab.route("**/v1/session", route => route.fulfill({ status: 401, json: { error: "unauthorized" } }));
  await signInTab.goto(origin);
  await expect(signInTab.locator(".hb-signin")).toHaveAttribute("data-theme", "dark");
  await assertHobAccessibility(signInTab);
  // Sign-in shows the same drawn wordmark as the header, lightened in dark.
  const signInMark = signInTab.getByRole("img", { name: "Hob", exact: true });
  await expect(signInMark.locator("img")).toBeVisible();
  assert.match(await signInMark.locator("img").evaluate(img => getComputedStyle(img).filter), /invert/, "sign-in kept the dark wordmark ink in dark");
  await themeChoice("System").check();
  assert.equal(await settingsTab.evaluate(() => localStorage.getItem("hob-theme")), null, "System kept a stored theme");
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "light");
  await expect(chatTab.locator(".hb")).toHaveAttribute("data-theme", "light");
  await expect(signInTab.locator(".hb-signin")).toHaveAttribute("data-theme", "light");
  assert.doesNotMatch(await signInMark.locator("img").evaluate(img => getComputedStyle(img).filter), /invert/, "sign-in lightened the wordmark in light");
  // With nothing stored, System follows the device again, even after a reload.
  await settingsTab.emulateMedia({ colorScheme: "dark" });
  await settingsTab.reload();
  await expect(settingsTab.locator(".hb")).toHaveAttribute("data-theme", "dark");
  assert.ok(await themeChoice("System").isChecked(), "System was not kept after a reload");
  // The scenery's two settings are kept in this browser.
  const moving = () => settingsTab.locator(".hb-scenery").evaluate(el => el.getAnimations({ subtree: true }).filter(animation => animation.playState === "running").length);
  const houseMoves = settingsTab.getByLabel("Let the house move"), followsClock = settingsTab.getByLabel("Follow my time of day");
  assert.ok(await moving() > 0, "the house stood still by default");
  await houseMoves.uncheck();
  await followsClock.uncheck();
  assert.equal(await moving(), 0, "the house kept moving when told not to");
  await settingsTab.reload();
  await expect(houseMoves).not.toBeChecked();
  await expect(followsClock).not.toBeChecked();
  await houseMoves.check();
  await settingsTab.emulateMedia({ reducedMotion: "reduce" });
  assert.equal(await moving(), 0, "the house moved for someone who asked for less motion");
  await themed.close();
});
