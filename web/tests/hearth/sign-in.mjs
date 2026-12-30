// Opening the workshop, a failed start and signing in.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  // Loading text has its own sky; a failed start offers another go.
  for (const [width, height, detail] of [[2560, 720, "starting"], [390, 720, "diagnostic".repeat(60)]]) {
    const startContext = await browser.newContext({ viewport: { width, height }, serviceWorkers: "block", reducedMotion: "reduce" });
    const page = await startContext.newPage();
    let answer;
    const asked = new Promise(resolve => { answer = resolve; });
    await page.route("**/v1/capabilities", async route => { await asked; await route.fulfill({ status: 503, json: { error: detail } }); });
    await page.goto(origin);
    await page.getByText("Opening the workshop", { exact: true }).waitFor();
    await assertHobAccessibility(page, ".hb-opening");
    answer();
    await page.getByRole("heading", { name: "We can’t reach Hob", level: 1, exact: true }).waitFor();
    await expect(page.locator(".hb-scenery")).toHaveCount(1);
    await assertHobAccessibility(page);
    const again = page.getByRole("button", { name: "Try now", exact: true });
    const box = await again.boundingBox();
    assert.ok(box.x >= 0 && box.x + box.width <= width, `Try now is off the side at ${width}px`);
    await page.unroute("**/v1/capabilities");
    // Coming back online tries again without a press.
    if (width === 390) await page.evaluate(() => window.dispatchEvent(new Event("online")));
    else await again.click();
    await page.locator(".hb-tabs, .hb-tabbar").first().waitFor();
    await startContext.close();
  }
  // Sign-in tells a stranger what Hob is, and explains a wrong code under the field it belongs to.
  for (const [width, height, theme] of [[1440, 900, "light"], [1440, 900, "dark"], [390, 844, "light"]]) {
    const signInContext = await browser.newContext({ viewport: { width, height }, colorScheme: theme, serviceWorkers: "block", reducedMotion: "reduce" });
    const page = await signInContext.newPage();
    await page.route("**/v1/session", route => route.fulfill({ status: 401, json: { error: route.request().method() === "POST" ? "invalid or expired login code" : "unauthorized" } }));
    await page.goto(origin);
    await expect(page.getByText("Give a job to an AI team on your own server. It asks before it acts.")).toBeVisible();
    await expect(page.getByRole("link", { name: "See how Hob works" })).toHaveAttribute("href", "https://github.com/jmylchreest/lobslaw#try-the-workshop");
    await expect(page.getByRole("link", { name: "Get a login token" })).toBeVisible();
    const code = page.getByLabel("One-time code");
    const signIn = page.getByRole("button", { name: "Sign in", exact: true });
    for (const target of [code, signIn]) {
      const box = await target.boundingBox();
      assert.ok(box && box.y >= 0 && box.y + box.height <= height, `${await target.evaluate(el => el.id || el.textContent)} is out of view at ${width}px`);
    }
    await code.fill("1234567890123456");
    await signIn.click();
    const error = page.getByRole("alert");
    await expect(error).toHaveText("That code didn’t work. Codes work once and expire after five minutes.");
    await expect(code).toBeFocused();
    await expect(code).toHaveAttribute("aria-invalid", "true");
    assert.equal(await code.getAttribute("aria-describedby"), "code-hint code-error");
    assert.ok(await error.evaluate(el => !!el.closest(".hb-sign-in")?.querySelector("#code")), "the error is not under the code field");
    await assertHobAccessibility(page);
    await signInContext.close();
  }
});
