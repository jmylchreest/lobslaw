import assert from "node:assert/strict";
import { expect } from "playwright/test";

export async function checkClarification(browser, origin, assertHobAccessibility) {
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 }, serviceWorkers: "block" });
  page.setDefaultTimeout(10000);
  try {
    await page.goto(origin + "/settings/delivery");
    const preference = page.getByRole("checkbox", { name: /Allow clarification questions/ });
    await expect(preference).not.toBeChecked();
    await preference.check();
    await page.goto(origin);
    const ask = async () => {
      await page.getByRole("textbox", { name: "Message", exact: true }).fill("Compare competitor prices");
      await page.getByRole("button", { name: "Send", exact: true }).click();
      await page.getByRole("form", { name: "Which billing period should I compare?" }).waitFor();
    };
    await ask();
    const field = page.getByRole("textbox", { name: "Your answer" });
    const send = page.getByRole("button", { name: "Send answer" });
    await expect(send).toBeDisabled();
    await assertHobAccessibility(page, ".hob-question");
    await page.reload();
    await page.getByRole("button", { name: "Both", exact: true }).click();
    await expect(field).toHaveValue("Both");
    await field.fill("a".repeat(2001));
    await expect(send).toBeDisabled();
    await expect(field).toHaveValue("a".repeat(2001));
    await field.fill("Both, in GBP");
    const nav = page.getByRole("navigation", { name: "Sections" });
    await nav.getByRole("link", { name: "Inbox", exact: true }).click();
    await page.getByText("Which billing period should I compare?", { exact: true }).first().waitFor();
    await nav.getByRole("link", { name: "Chat", exact: true }).click();
    await expect(field).toHaveValue("Both, in GBP");
    await assertHobAccessibility(page, ".hob-question");
    await page.setViewportSize({ width: 375, height: 780 });
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    const submissions = [];
    await page.route("**/chat-turns/*/answer", route => {
      submissions.push(route.request().postDataJSON());
      return submissions.length === 1 ? route.abort() : route.continue();
    });
    await send.click();
    await expect(page.locator(".hob-question [role=alert]")).toBeVisible();
    await expect(field).toHaveValue("Both, in GBP");
    await send.focus();
    await page.keyboard.press("Enter");
    await page.getByText(/This preview uses sample prices/).waitFor();
    assert.equal(submissions.length, 2);
    assert.deepEqual(submissions[0], submissions[1]);
    await expect(field).toHaveCount(0);
    const receipt = page.getByText("Both, in GBP", { exact: true });
    await expect(receipt).toHaveCount(1);
    await page.reload();
    await expect(receipt).toHaveCount(1);
    await ask();
    await page.getByRole("button", { name: "Stop work", exact: true }).click();
    await expect(field).toHaveCount(0);
  } finally {
    await page.close();
  }
}
