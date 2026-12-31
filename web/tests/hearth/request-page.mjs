// The request page: reading one, every choice it offers, the next one, phones and the sample.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { freed, gate, operation, request, requestDesk, settled } from "./helpers/requests.mjs";
import { assertHobAccessibility, assertTapArea, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  const desk = requestDesk(browser), { put, move } = desk;
  const { context, page, main, allow, said, read } = await desk.open({ viewport: { width: 1440, height: 950 } });
  const button = name => main.getByRole("button", { name, exact: true });
  const heading = name => main.getByRole("heading", { level: 1, name, exact: true });
  const beside = name => page.getByRole("complementary", { name: "Chat" }).getByRole("heading", { name, exact: true });

  // Home links to the page, which shows the request whole, with the asking hob beside it.
  put(request("first"), request("second", { actor: "bot:fern", operation: { summary: "More tool calls", requiresBudgetExtension: true } }));
  await page.goto(origin);
  await main.getByRole("link", { name: "Review", exact: true }).and(main.locator('[href="/approvals/first"]')).click();
  await heading("Pip needs your approval").waitFor();
  assert.equal(await main.locator("pre").first().textContent(), `tool:web_fetch  https://example.com/prices\n${JSON.stringify(operation.parameters, null, 2)}`);
  await beside("Pip").waitFor();
  assert.equal(await page.getByRole("dialog").count(), 0);
  await expect(main.getByRole("heading", { level: 2, name: "Pip", exact: true }), "the reader did not start at the request").toBeFocused();
  // Judged once the choices are free; held ones are faded on purpose.
  await freed(allow);
  await settled(main);
  await assertHobAccessibility(page, "main");

  // From the keyboard. Nothing shows as decided until the server accepts.
  const { held, release } = gate();
  // The worker may already have picked it up by the next read.
  desk.answer = async ({ accept }) => { await held; await accept(); move("first", "RUNNING", "3"); };
  await main.getByRole("heading", { level: 2, name: "Pip", exact: true }).focus();
  const focused = control => control.evaluate(el => el === document.activeElement);
  for (let i = 0; i < 60 && !await focused(allow); i++) await page.keyboard.press("Tab");
  await expect(allow, "Tab never reached Allow once").toBeFocused();
  await page.keyboard.press("Enter");
  await expect(said).toHaveText("Sending…");
  await expect(allow, "the pressed button lost focus while sending").toBeFocused();
  await page.keyboard.press("Enter");
  await page.keyboard.press("Enter");
  release();
  await expect(said).toHaveText("Allowed once.");
  await expect(said, "focus was not moved to what happened").toBeFocused();
  assert.deepEqual(desk.posted, [{ id: "first", action: "decide", revision: "1", choice: "once" }]);
  await expect(allow).toHaveCount(0);
  assert.equal(page.url(), `${origin}/approvals/first`, "the page moved by itself");
  await read();
  await main.getByText("The agent is carrying out this task.").waitFor();
  await expect(said, "what happened was lost once the worker moved on").toHaveText("Allowed once.");
  desk.answer = undefined;

  // The next request starts clean, and counts extra data in megabytes.
  await main.getByRole("link", { name: "Next request" }).click();
  await heading("Fern has reached the limit").waitFor();
  await expect(said).toHaveText("");
  await beside("Fern").waitFor();
  await expect(button("Add it and carry on")).toBeDisabled();
  await main.getByLabel("Extra data, MB").fill("2");
  await button("Add it and carry on").click();
  await expect(said).toHaveText("Added. The job is queued to carry on.");
  assert.deepEqual(desk.posted.at(-1), { id: "second", action: "decide", revision: "1", choice: "budget_extension", extra_budget: { tool_calls: 0, spend_usd: 0, egress_bytes: 2_000_000 } });
  await main.getByRole("link", { name: "Back to Home" }).waitFor();

  // Every other choice sends its own words to the server.
  const unknown = { state: "OUTCOME_UNKNOWN" };
  for (const [record, press, sent, told] of [
    [{}, "Allow this for the whole job", { action: "decide", choice: "operation" }, "Allowed for the whole job."],
    [{}, "Allow any tool:web_fetch marked reads for this job", { action: "decide", choice: "risk_labels" }, "Allowed any tool:web_fetch marked reads for this job."],
    [{}, "No", { action: "decide", choice: "deny" }, "Refused."],
    [{}, "stop the whole job", { action: "cancel" }, "Stopped. Nothing more will be allowed."],
    [{ state: "RUNNING" }, "Stop the whole job", { action: "cancel" }, "Stopped. Nothing more will be allowed."],
    [{ ...unknown, recoverable: true }, "Try again", { action: "recover", acknowledge_duplicate_risk: true }, "Recovered. It needs a fresh approval before carrying on."],
    [{ ...unknown, restartable: true }, "Try again", { action: "restart", acknowledge_duplicate_risk: true }, "Queued to start again from the beginning."],
    [unknown, "Close it, don’t try again", { action: "cancel" }, "Closed. It won’t be tried again."],
  ]) {
    put(request("choice", record));
    await page.goto(`${origin}/approvals/choice`);
    await main.locator("pre").first().waitFor();
    if (press.startsWith("Allow any")) await main.getByText("Allow more than this").click();
    if (press === "Try again") {
      await expect(button(press)).toBeDisabled();
      await main.getByLabel("I understand trying again could do it twice.").check();
    }
    await button(press).click();
    await expect(said, `${press} said nothing`).toHaveText(told);
    assert.deepEqual(desk.posted, [{ id: "choice", revision: "1", ...sent }], press);
  }
  await context.close();

  // Phones: nothing sideways, and every choice is big enough to press.
  put(request("phone", { untrustedExposure: true }));
  for (const [width, colorScheme] of [[390, "light"], [320, "dark"]]) {
    const phone = await desk.open({ viewport: { width, height: 800 }, colorScheme, hasTouch: true, isMobile: true });
    await phone.page.goto(`${origin}/approvals/phone`);
    for (const name of ["Allow once", "Allow this for the whole job", "No", "stop the whole job"]) {
      await assertTapArea(name, phone.main.getByRole("button", { name, exact: true }));
    }
    assert.ok(await phone.page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `sideways scroll at ${width}`);
    await freed(phone.allow);
    await settled(phone.main);
    await assertHobAccessibility(phone.page, "main");
    await phone.context.close();
  }

  // Only the sample answers in one click, here as on Home.
  const sample = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block" });
  await sample.goto(`${origin}/approvals/sample`);
  const card = sample.getByRole("main");
  await card.getByRole("heading", { level: 2, name: "Fern wants to open Sample notebook" }).waitFor();
  await card.getByRole("button", { name: "Approve once", exact: true }).click();
  await card.getByText("This one has been answered.").waitFor();
  await expect(card.getByRole("button", { name: "Approve once" })).toHaveCount(0);
  await sample.close();
});
