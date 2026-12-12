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
    const composer = page.getByRole("textbox", { name: "Message", exact: true });
    await expect(composer).toBeFocused();
    const receipt = page.getByText("Both, in GBP", { exact: true });
    await expect(receipt).toHaveCount(1);
    await composer.fill("Hello");
    await page.getByRole("button", { name: "Send", exact: true }).click();
    await page.getByText(/Hello! You’re in the sample workshop/).waitFor();
    await page.reload();
    await expect(receipt).toHaveCount(1);
    await ask();
    await page.getByRole("button", { name: "Stop work", exact: true }).press("Enter");
    await expect(field).toHaveCount(0);
    await expect(composer).toBeFocused();

    // Two jobs for the same bot. Only the originating thread can answer.
    await page.setViewportSize({ width: 1280, height: 900 });
    const createJob = title => page.evaluate(async title => {
      const response = await fetch("/v1/hearth/jobs", {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ request: crypto.randomUUID(), title, outcome: "Check the prices", bot: "bracken", team: "hollow", context: "", formats: [] }),
      });
      if (!response.ok) throw new Error(await response.text());
      return (await response.json()).id;
    }, title);
    const job = await createJob("Annual comparison");
    const sibling = await createJob("Discount check");
    const thread = id => page.goto(origin + "/threads/" + id);
    await thread(job);
    const box = page.getByRole("textbox", { name: "Message Bracken about this job" });
    await box.fill("Compare competitor prices");
    await box.press("Enter");
    await expect(field).toBeVisible();
    await thread(sibling);
    await expect(page.getByRole("link", { name: /needs your input in chat/ })).toHaveAttribute("href", "/");
    await expect(field).toHaveCount(0);
    await thread(job);
    await field.fill("Both for the annual review");
    await send.press("Enter");
    await expect(box).toBeFocused();
    const jobReceipt = page.locator(".hb-job-thread .answer-receipt").filter({ hasText: "Both for the annual review" });
    await expect(jobReceipt).toHaveCount(1);
    await page.reload();
    await expect(jobReceipt).toHaveCount(1);
  } finally {
    await page.close();
  }
}
