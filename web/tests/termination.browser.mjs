import assert from "node:assert/strict";
import { expect } from "playwright/test";

export async function checkTermination(browser, origin, assertHobAccessibility) {
  const page = await browser.newPage({ serviceWorkers: "block" });
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  const entry = page.getByRole("button", { name: "Terminate a hob", exact: true });
  const dialog = page.getByRole("dialog", { name: /Pip/ });
  const button = name => dialog.getByRole("button", { name, exact: true });
  const confirm = button("Terminate Pip");
  const requests = [];
  const response = Promise.withResolvers();
  try {
    await page.goto(origin + "/hobs/pip");
    await expect(page.getByRole("heading", { name: "Pip", exact: true })).toBeVisible();
    await expect(entry).toHaveCount(0); // The sample cast is fixed.
    await page.route("**/v1/hearth", async route => {
      const original = await route.fetch();
      await route.fulfill({ response: original, json: { ...await original.json(), demo: false } });
    });
    // Leave the preview's roster unchanged to simulate a stale read after deletion.
    await page.route("**/v1/bots/*", route => {
      if (route.request().method() !== "DELETE") return route.continue();
      requests.push(new URL(route.request().url()).pathname);
      if (requests.length === 1) return route.fulfill({ status: 403, json: { error: "Permission denied" } });
      if (requests.length === 2) return response.promise.then(() => route.fulfill({ status: 204 }));
      return route.fulfill({ status: 204 });
    });

    await page.goto(origin + "/hobs/bracken");
    await expect(page.getByRole("heading", { name: "Bracken", exact: true })).toBeVisible();
    await expect(entry).toHaveCount(0);
    await page.goto(origin + "/bots/pip");
    await page.getByRole("button", { name: "Settings", exact: true }).click();
    await entry.click();
    await expect(button("Cancel")).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    await expect(entry).toBeFocused();
    assert.deepEqual(requests, []);

    await page.goto(origin + "/hobs");
    await page.getByRole("link", { name: "Pip", exact: true }).click();
    await entry.click();
    await expect(dialog).toContainText("This can’t be undone.");
    await assertHobAccessibility(page, ".hb-terminate");
    await confirm.click();
    await expect(dialog.getByRole("alert")).toHaveText("Permission denied");
    await expect(dialog.locator(".hb-farewell.done")).toHaveCount(0);
    await confirm.click();
    await expect(button("Terminating…")).toBeDisabled();
    await page.keyboard.press("Escape");
    await expect(dialog).toBeVisible();
    await expect(dialog.locator(".hb-farewell.done")).toHaveCount(0);
    response.resolve();
    await expect(dialog).toContainText("Pip has been terminated.");
    await expect(page).toHaveURL(origin + "/hobs");
    const head = dialog.locator(".hob-head");
    await expect(head).toHaveCSS("animation-name", "hb-roll");
    await button("Replay").click();
    await expect.poll(() => head.evaluate(el => el.getAnimations().some(a => a.playState === "running"))).toBe(true);
    await assertHobAccessibility(page, ".hb-terminate");
    await button("Done").click();
    await expect(page.getByRole("article")).toHaveCount(2);
    await expect(page.getByRole("link", { name: "Pip", exact: true })).toHaveCount(0);
    assert.deepEqual(requests, ["/v1/bots/pip", "/v1/bots/pip"]);

    await page.setViewportSize({ width: 320, height: 640 });
    await page.emulateMedia({ reducedMotion: "reduce", colorScheme: "dark" });
    await page.goto(origin + "/hobs/pip");
    await entry.click();
    await assertHobAccessibility(page, ".hb-terminate");
    await confirm.click();
    await expect(button("Done")).toBeVisible();
    await expect(button("Replay")).toBeHidden();
    await expect(head).toHaveCSS("animation-name", "none");
    await expect(dialog.locator(".stare")).toHaveCSS("opacity", "1");
    assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth));
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    assert.equal(requests.length, 3);
    // The team console also has bot settings on nodes without the Hearth.
    await page.route("**/v1/capabilities", async route => {
      const original = await route.fetch();
      await route.fulfill({ response: original, json: { ...await original.json(), hearth: false } });
    });
    await page.route("**/v1/bots", async route => {
      const original = await route.fetch();
      const { bots } = await original.json();
      await route.fulfill({ response: original, json: { bots: bots.filter(b => requests.length < 4 || b.id !== "pip") } });
    });
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(origin + "/bots/pip");
    await page.getByRole("button", { name: "Settings", exact: true }).click();
    await entry.click();
    await assertHobAccessibility(page, ".hb-terminate");
    await confirm.click();
    await expect(button("Done")).toBeVisible();
    await expect(page).toHaveURL(origin + "/");
    await button("Done").click();
    await expect(page.locator('a[href="/bots/pip"]')).toHaveCount(0);
    assert.equal(requests.length, 4);
    assert.deepEqual(errors, []);
  } finally {
    response.resolve();
    await page.close();
  }
}
