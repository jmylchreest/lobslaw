import { test, expect } from "@playwright/test";
const docs = "http://127.0.0.1:18743";
const site = "http://127.0.0.1:18742";
for (const width of [390, 768, 1280]) {
  test("Orchard at " + width, async ({ page }, testInfo) => {
    await page.setViewportSize({ width, height: 880 });
    const errors: string[] = [];
    page.on("pageerror", (e) => errors.push(e.message));
    page.on("response", (r) => {
      if (r.status() >= 400) errors.push(r.url());
    });
    for (const [name, url] of [
      ["home", site],
      ["team", site + "/team/"],
      ["handbook", docs],
    ]) {
      await page.goto(url);
      await page.waitForURL(
        name === "handbook" ? "**/docs/v/current/" : url + "**",
      );
      await expect(page.locator("h1")).toBeVisible();
      await page.evaluate(() => document.fonts.ready);
      await expect
        .poll(() => page.evaluate(() => document.documentElement.scrollWidth))
        .toBeLessThanOrEqual(width);
      await page.screenshot({
        path: testInfo.outputPath(name + ".png"),
        fullPage: true,
      });
    }
    const card = page.locator(".recipes article:visible");
    await expect(card).toHaveCount(1);
    const first = await card.innerText();
    await page.getByText("Another guide").click();
    expect(await card.innerText()).not.toBe(first);
    for (const href of await page
      .locator("main a")
      .evaluateAll((ls) => ls.map((l) => (l as HTMLAnchorElement).href))) {
      expect((await page.request.get(href)).ok(), href).toBeTruthy();
    }
    await page.locator(".appearance label[title=Dark]").click();
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await page.screenshot({
      path: testInfo.outputPath("dark.png"),
      fullPage: true,
    });
    await page.locator("h1").click();
    await page.keyboard.press("/");
    await page.locator(".search-input").fill("scheduler");
    await expect(page.locator(".search-hit").first()).toBeVisible();
    await page.keyboard.press("Enter");
    await expect(page.locator(".reader")).toBeVisible();
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    expect(errors).toEqual([]);
  });
}
test("static fallback exposes every guide", async ({ browser }) => {
  const page = await browser.newPage({ javaScriptEnabled: false });
  await page.goto(docs + "/docs/v/current/");
  await expect(page.locator(".recipes article:visible")).toHaveCount(3);
  await expect(page.locator("[data-next]")).toBeHidden();
  await page.close();
});
