// The request page: every choice, a refusal, a change under the reader, and the sample.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertTapArea, workshop } from "./workshop.mjs";

const CHANGED = "This request changed while it was open. Check it again before deciding.";
const waiting = "TASK_APPROVAL_STATE_WAITING";
const base = (id, fields) => ({ id, actor: "bot:pip", revision: "1", state: waiting, createdAt: new Date().toISOString(), ...fields });
const operation = { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page", grantable: true, labels: ["reads"], parameters: { url: "https://example.com/prices" } };

await workshop(async ({ browser, origin }) => {
  let records = {}, posted = [], held = Promise.resolve(), refuse, movedOn;
  const put = (...list) => { records = Object.fromEntries(list.map(record => [record.id, record])); posted = []; refuse = movedOn = undefined; held = Promise.resolve(); };
  const idOf = url => decodeURIComponent(new URL(url).pathname.split("/")[3]);
  async function open(options = {}) {
    const context = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    context.setDefaultTimeout(10_000);
    await context.route("**/v1/task-approvals?**", route => route.fulfill({ json: { records: Object.values(records) } }));
    await context.route(url => /^\/v1\/task-approvals\/[^/]+$/.test(url.pathname), route => {
      const record = records[idOf(route.request().url())];
      return route.fulfill(record ? { json: { record } } : { status: 404, json: { error: "not found" } });
    });
    await context.route(url => /^\/v1\/task-approvals\/[^/]+\/(decide|cancel|recover|restart)$/.test(url.pathname), async route => {
      const id = idOf(route.request().url()), action = route.request().url().split("/").at(-1), body = route.request().postDataJSON();
      posted.push({ id, action, ...body });
      await held;
      if (refuse) return route.fulfill(refuse());
      const state = action === "cancel" ? "CANCELLED" : body.choice === "deny" ? "DENIED" : "READY";
      records[id] = { ...records[id], revision: String(Number(body.revision) + 1), state: `TASK_APPROVAL_STATE_${state}` };
      const record = records[id];
      // The worker may already have picked it up by the next read.
      if (movedOn) records[id] = { ...record, revision: String(Number(record.revision) + 1), state: movedOn };
      return route.fulfill({ json: { record } });
    });
    return { context, page: await context.newPage() };
  }
  const hold = () => { let release; held = new Promise(resolve => { release = resolve; }); return release; };
  const focused = locator => locator.evaluate(el => el === document.activeElement);
  async function tabTo(page, locator) {
    for (let i = 0; i < 60; i++) {
      if (await focused(locator)) return;
      await page.keyboard.press("Tab");
    }
    assert.fail(`Tab never reached ${locator}`);
  }

  const { context, page } = await open();
  const main = page.getByRole("main");
  const said = main.locator(".hb-review-said");
  const button = name => main.getByRole("button", { name, exact: true });
  const heading = name => main.getByRole("heading", { level: 1, name, exact: true });

  // Home links to the page, which shows the request whole, with the asking hob beside it.
  put(base("first", { operation }), base("second", { actor: "bot:fern", operation: { summary: "More tool calls", requiresBudgetExtension: true } }));
  await page.goto(origin);
  await main.getByRole("link", { name: "Review", exact: true }).and(main.locator('[href="/approvals/first"]')).click();
  await heading("Pip needs your approval").waitFor();
  assert.equal(await main.locator("pre").first().textContent(), `tool:web_fetch  https://example.com/prices\n${JSON.stringify(operation.parameters, null, 2)}`);
  await page.getByRole("complementary", { name: "Chat" }).getByRole("heading", { name: "Pip", exact: true }).waitFor();
  assert.equal(await page.getByRole("dialog").count(), 0);
  await expect(main.getByRole("heading", { level: 2, name: "Pip", exact: true }), "the reader did not start at the request").toBeFocused();
  // Judged once the choices are free; held ones are faded on purpose.
  await expect(button("Allow once")).not.toHaveAttribute("aria-disabled", "true");
  const still = target => expect.poll(() => target.getByRole("main").evaluate(el => el.getAnimations({ subtree: true }).filter(a => a.effect.getTiming().iterations !== Infinity && a.playState === "running").length)).toBe(0);
  await still(page);
  await assertHobAccessibility(page, "main");

  // From the keyboard. Nothing shows as decided until the server accepts.
  let release = hold();
  movedOn = "TASK_APPROVAL_STATE_RUNNING";
  await tabTo(page, button("Allow once"));
  await page.keyboard.press("Enter");
  await expect(said).toHaveText("Sending…");
  assert.ok(await focused(button("Allow once")), "the pressed button lost focus while sending");
  await page.keyboard.press("Enter");
  await page.keyboard.press("Enter");
  release();
  await expect(said).toHaveText("Allowed once.");
  await expect(said, "focus was not moved to what happened").toBeFocused();
  assert.deepEqual(posted, [{ id: "first", action: "decide", revision: "1", choice: "once" }]);
  assert.equal(await button("Allow once").count(), 0);
  assert.equal(page.url(), `${origin}/approvals/first`, "the page moved by itself");
  await main.getByText("The agent is carrying out this task.").waitFor();
  await page.waitForResponse(response => new URL(response.url()).pathname === "/v1/task-approvals/first", { timeout: 8000 });
  await expect(said, "what happened was lost once the worker moved on").toHaveText("Allowed once.");
  await main.getByRole("link", { name: "Next request" }).waitFor();
  movedOn = undefined;

  // The next request starts clean, and counts extra data in megabytes.
  await main.getByRole("link", { name: "Next request" }).click();
  await heading("Fern has reached the limit").waitFor();
  await expect(said).toHaveText("");
  await page.getByRole("complementary", { name: "Chat" }).getByRole("heading", { name: "Fern", exact: true }).waitFor();
  await expect(button("Add it and carry on")).toBeDisabled();
  await main.getByLabel("Extra data, MB").fill("2");
  await button("Add it and carry on").click();
  await expect(said).toHaveText("Added. The job is queued to carry on.");
  assert.deepEqual(posted.at(-1), { id: "second", action: "decide", revision: "1", choice: "budget_extension", extra_budget: { tool_calls: 0, spend_usd: 0, egress_bytes: 2_000_000 } });
  await main.getByRole("link", { name: "Back to Home" }).waitFor();

  // Every other choice sends its own words to the server.
  const unknown = { state: "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN", operation };
  for (const [record, press, sent, told] of [
    [{ operation }, "Allow this for the whole job", { action: "decide", choice: "operation" }, "Allowed for the whole job."],
    [{ operation }, "Allow any tool:web_fetch marked reads for this job", { action: "decide", choice: "risk_labels" }, "Allowed any tool:web_fetch marked reads for this job."],
    [{ operation }, "No", { action: "decide", choice: "deny" }, "Refused."],
    [{ operation }, "stop the whole job", { action: "cancel" }, "Stopped. Nothing more will be allowed."],
    [{ operation, state: "TASK_APPROVAL_STATE_RUNNING" }, "Stop the whole job", { action: "cancel" }, "Stopped. Nothing more will be allowed."],
    [{ ...unknown, recoverable: true }, "Try again", { action: "recover", acknowledge_duplicate_risk: true }, "Recovered. It needs a fresh approval before carrying on."],
    [{ ...unknown, restartable: true }, "Try again", { action: "restart", acknowledge_duplicate_risk: true }, "Queued to start again from the beginning."],
    [unknown, "Close it, don’t try again", { action: "cancel" }, "Closed. It won’t be tried again."],
  ]) {
    put(base("choice", record));
    await page.goto(`${origin}/approvals/choice`);
    await main.locator("pre").first().waitFor();
    if (press.startsWith("Allow any")) await main.getByText("Allow more than this").click();
    if (press === "Try again") {
      await expect(button(press)).toBeDisabled();
      await main.getByLabel("I understand trying again could do it twice.").check();
    }
    await button(press).click();
    await expect(said, `${press} said nothing`).toHaveText(told);
    assert.deepEqual(posted, [{ id: "choice", revision: "1", ...sent }], press);
  }

  // A refusal that changed nothing says why, and keeps the buttons and focus.
  put(base("refused", { operation }));
  refuse = () => ({ status: 500, json: { error: "the store is busy" } });
  await page.goto(`${origin}/approvals/refused`);
  await button("Allow once").click();
  await expect(said).toHaveText("The server couldn’t confirm your answer. the store is busy. It is unchanged and still waiting.");
  await button("Check again").click();
  await main.getByText("Checked just now. It is unchanged.").waitFor();
  assert.equal(posted.length, 1);

  // A refusal because the request changed shows the new one and says so.
  refuse = () => {
    records.refused = { ...records.refused, revision: "2", operation: { ...operation, resource: "https://example.com/other" } };
    return { status: 409, json: { error: "task revision changed" } };
  };
  await button("Allow once").click();
  await expect(said).toHaveText("Your answer wasn’t taken. task revision changed. It has changed since. Check it again.");
  await expect(main.locator("pre").first()).toContainText("https://example.com/other");
  refuse = undefined;
  await expect(button("Allow once")).not.toHaveAttribute("aria-disabled", "true");
  await button("Allow once").click();
  await expect(said).toHaveText("Allowed once.");
  assert.equal(posted.at(-1).revision, "2");

  // Changed by someone else: said so, and a press is not taken straight away.
  put(base("moved", { operation }));
  await page.goto(`${origin}/approvals/moved`);
  await button("Allow once").waitFor();
  records.moved = { ...records.moved, revision: "2", operation: { ...operation, resource: "https://example.com/swapped" } };
  await expect(said).toHaveText(CHANGED, { timeout: 8000 });
  await button("Allow once").click({ force: true });
  assert.deepEqual(posted, [], "a press landed on a request that had just changed");
  await expect(button("Allow once")).not.toHaveAttribute("aria-disabled", "true");
  records.moved = { ...records.moved, revision: "3", state: "TASK_APPROVAL_STATE_DENIED" };
  await heading("Pip’s request").waitFor({ timeout: 8000 });
  await expect(button("Allow once")).toHaveCount(0);
  await expect(main.getByRole("heading", { level: 2, name: "Pip", exact: true }), "focus was lost with the buttons").toBeFocused();

  // Gone while open, and gone before.
  put(base("vanishes", { operation }));
  await page.goto(`${origin}/approvals/vanishes`);
  await button("Allow once").waitFor();
  delete records.vanishes;
  await heading("That request has gone").waitFor({ timeout: 8000 });
  await expect(main.getByRole("button")).toHaveCount(0);
  await page.goto(`${origin}/approvals/never-was`);
  await heading("That request has gone").waitFor();

  // A late answer stays with its own request.
  put(base("slow", { operation }), base("other", { actor: "bot:fern", operation: { ...operation, summary: "Open the rates page" } }));
  release = hold();
  await page.goto(`${origin}/approvals/slow`);
  await button("Allow once").click();
  await expect(said).toHaveText("Sending…");
  await main.getByRole("link", { name: "All requests" }).click();
  await main.getByRole("link", { name: /^Review: Open the rates page/ }).click();
  await heading("Fern needs your approval").waitFor();
  const answered = page.waitForResponse("**/v1/task-approvals/slow/decide");
  release();
  await answered;
  await expect(button("Allow once")).not.toHaveAttribute("aria-disabled", "true");
  await expect(said, "a late answer landed on another request").toHaveText("");
  assert.deepEqual(posted.map(p => p.id), ["slow"]);

  // Asking why posts a question in the panel and decides nothing.
  put(base("why", { operation }));
  await page.goto(`${origin}/approvals/why`);
  const question = page.waitForRequest(request => request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns");
  await button("Ask Pip why").click();
  assert.equal((await question).postDataJSON().bot, "pip");
  await page.getByRole("complementary", { name: "Chat" }).locator(".thread .msg.me").last().getByText("Why are you asking for this permission?").waitFor();
  assert.equal(page.url(), `${origin}/approvals/why`);
  assert.deepEqual(posted, []);
  await context.close();

  // Phones: nothing sideways, and every choice is big enough to press.
  for (const [width, colorScheme] of [[390, "light"], [320, "dark"]]) {
    const phone = await open({ viewport: { width, height: 800 }, colorScheme, hasTouch: true, isMobile: true });
    put(base("phone", { operation, untrustedExposure: true }));
    await phone.page.goto(`${origin}/approvals/phone`);
    for (const name of ["Allow once", "Allow this for the whole job", "No", "stop the whole job"]) {
      await assertTapArea(name, phone.page.getByRole("main").getByRole("button", { name, exact: true }));
    }
    assert.ok(await phone.page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `sideways scroll at ${width}`);
    await expect(phone.page.getByRole("main").getByRole("button", { name: "Allow once", exact: true })).not.toHaveAttribute("aria-disabled", "true");
    await still(phone.page);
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
