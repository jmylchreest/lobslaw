// Home: its cards, answering requests, checking again and the chat beside.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

// The headline follows the hour, so it is always half past seven.
const evening = new Date();
evening.setUTCHours(19, 30, 0, 0);

await workshop(async ({ browser, origin, post, snapshot }) => {
  const open = async prepare => {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC" });
    const page = await context.newPage();
    await page.clock.install({ time: evening });
    await prepare?.(page);
    await page.goto(origin);
    await page.getByRole("status").getByText(/^Checked at/).waitFor();
    return page;
  };
  const workspace = url => url.pathname === "/v1/hearth";
  const changed = change => async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: change(await response.json()) });
  };
  const ask = async (request, title, bot) => {
    const { id } = await post("/v1/hearth/jobs", { request, title, outcome: "Check it [sample approval]", bot, team: "hollow", context: "", formats: [] });
    // The sample takes a moment to ask, longer on a busy machine.
    await expect.poll(async () => (await snapshot()).jobs.find(job => job.id === id).state, { timeout: 30_000 }).toBe("waiting");
  };

  const page = await open(), main = page.getByRole("main");
  const headline = main.getByRole("heading", { level: 1 });
  const requests = main.getByRole("article");
  const panel = page.getByRole("complementary", { name: "Chat", exact: true });
  const said = text => page.getByRole("status").getByText(text, { exact: true });
  await expect(headline).toHaveText("Nearly done for today.");
  await main.getByText("One request, nothing else running.", { exact: true }).waitFor();
  await expect(main.locator('[aria-busy="true"]')).toHaveCount(0);

  // Cards keep their order. Without room, the chat becomes a button.
  for (const [width, beside] of [[1440, true], [1280, true], [1024, false]]) {
    await page.setViewportSize({ width, height: 900 });
    await expect(panel).toHaveCount(beside ? 1 : 0);
    await expect(page.getByRole("link", { name: "Chat with Bracken", exact: true })).toHaveCount(beside ? 0 : 1);
    assert.deepEqual(await main.getByRole("heading", { level: 2 }).allTextContents(), ["Hazel wants to open Sample notebook", "New for you", "Running", "Later today"], `the cards are out of order at ${width}px`);
  }
  await page.setViewportSize({ width: 1440, height: 900 });

  // The sample's request is answered here, not on another page.
  const hazel = main.getByRole("article", { name: "Hazel wants to open Sample notebook", exact: true });
  assert.deepEqual(await hazel.getByRole("button").allInnerTexts(), ["Approve once", "Deny", "Ask why"]);
  await expect(hazel.getByRole("button", { name: "Ask why", exact: true })).toHaveAccessibleDescription("Hazel wants to open Sample notebook");
  await expect(hazel.getByRole("link")).toHaveCount(0);

  // No calendar yet is not a failed one.
  const day = main.getByRole("region", { name: "Later today", exact: true });
  await expect(day.getByRole("link", { name: "How to connect (opens the guide in a new tab)", exact: true })).toHaveAttribute("href", /docs\/user\/features\/google-calendar\.md$/);
  await expect(day.getByText("Calendar couldn’t be refreshed.", { exact: true })).toHaveCount(0);

  // Catch me up says what it does, keeping focus and draft.
  const message = panel.getByRole("textbox", { name: "Message", exact: true });
  const catchUp = main.getByRole("button", { name: "Catch me up", exact: true });
  await message.fill("Keep this draft");
  for (const source of ["/v1/task-approvals", "/v1/activity"]) {
    let release;
    const held = new Promise(resolve => { release = resolve; });
    const reading = url => url.pathname === source;
    await page.route(reading, async route => { await held; await route.continue(); });
    await catchUp.focus();
    await page.keyboard.press("Enter");
    await said("Checking the workshop…").waitFor();
    release();
    await page.getByRole("status").getByText(/^Checked at/).waitFor();
    await expect(catchUp).toBeFocused();
    await page.unroute(reading);
  }
  await expect(message).toHaveValue("Keep this draft");

  // Two requests show. Answering one never puts focus on another answer.
  await ask("home-1", "Supplier price list", "hazel");
  await ask("home-2", "Support summary", "quill");
  await expect(requests).toHaveCount(2);
  const all = main.getByRole("button", { name: "See all 3 requests", exact: true }), fewer = main.getByRole("button", { name: "Show fewer requests", exact: true });
  await all.press("Enter");
  await expect(requests).toHaveCount(3);
  await expect(fewer).toBeFocused();
  await fewer.press("Enter");
  await expect(requests).toHaveCount(2);
  await expect(main.getByRole("region", { name: "New for you", exact: true })).toHaveCount(0);
  // Two requests can share a heading, so compare their details.
  const first = requests.first().getByText(/^Read-only, for /);
  const focus = () => page.evaluate(() => {
    const now = document.activeElement;
    return !now?.closest("main") ? "lost" : /^(Approv|Den)/.test(now.textContent) && now.matches("button") ? "on an answer" : "on the page";
  });
  for (const [left, action, receipt] of [[2, "Approve once", "Approved once."], [1, "Deny", "Denied."]]) {
    const answered = await first.textContent();
    await requests.first().getByRole("button", { name: action, exact: true }).click();
    await page.getByRole("status").filter({ hasText: receipt }).waitFor();
    await expect(requests.filter({ hasText: answered })).toHaveCount(0);
    await expect(requests).toHaveCount(left);
    await expect(all).toHaveCount(0);
    await expect.poll(focus, `where focus went after ${action}`).toBe("on the page");
  }
  await requests.getByRole("button", { name: "Approve once", exact: true }).click();
  await expect(requests).toHaveCount(0);
  await expect(headline).not.toHaveText(/Nearly done|needs? you\.$/);
  await expect.poll(() => page.evaluate(() => document.activeElement?.closest("main") !== null), "focus fell to the page after the last request").toBe(true);
  // Checking again brings none of them back.
  await catchUp.click();
  await page.getByRole("status").getByText(/^Checked at/).waitFor();
  await expect(requests).toHaveCount(0);
  await expect(message).toHaveValue("Keep this draft");

  // New work is listed once and opens to be read.
  const news = main.getByRole("region", { name: "New for you", exact: true });
  const report = news.getByRole("link", { name: "What people keep asking us", exact: true });
  await expect(report).toHaveAttribute("href", "/inbox/support-report");
  await expect(news.getByRole("link", { name: "All unread", exact: true })).toHaveAttribute("href", "/artifacts?show=unread");
  await report.click();
  await main.getByRole("heading", { name: "What people keep asking us", level: 1, exact: true }).waitFor();

  // Ask why stays on Home when the hob is already beside it.
  await ask("home-3", "Packing list", "hazel");
  await page.getByRole("link", { name: "Hob home", exact: true }).click();
  await panel.getByRole("button", { name: "Chat with Hazel", exact: true }).click();
  await requests.getByRole("button", { name: "Ask why", exact: true }).click();
  await expect(panel.locator(".msg.me").filter({ hasText: "Why are you asking for this permission?" })).toBeFocused();
  assert.equal(new URL(page.url()).pathname, "/", "asking the hob beside Home left Home");
  await expect(requests).toHaveCount(1);

  // Losing the server keeps the page and says how old it is.
  await page.route(workspace, route => route.fulfill({ status: 503, json: { error: "Away" } }));
  await page.clock.runFor(5000);
  await main.getByRole("alert").filter({ hasText: "Can’t reach Hob just now." }).waitFor();
  await expect(requests).toHaveCount(1);
  await page.context().close();

  // One of two handed-out steps is done, and a real task waits.
  const handedAt = new Date(evening - 60_000).toISOString(), doneAt = new Date(evening - 30_000).toISOString();
  const step = { sender: "bot:bracken", kind: "task", priority: 0, attempts: 1, origin_turn_id: "underway-turn" };
  const busy = await open(async page => {
    await page.route(url => url.pathname === "/v1/activity", route => route.fulfill({ json: { items: [
      { ...step, id: "underway-check", recipient: "hazel", status: "done", subject: "Check the price list", created_at: handedAt, completed_at: doneAt },
      { ...step, id: "underway-write", recipient: "quill", status: "claimed", subject: "Write up the price changes", created_at: doneAt },
    ] } }));
    await page.route(url => url.pathname === "/v1/task-approvals", route => route.fulfill({ json: { records: [
      { id: "real-task", actor: "bot:quill", state: "TASK_APPROVAL_STATE_WAITING", revision: "3", createdAt: handedAt, operation: { action: "send", resource: "email", summary: "Send the price summary" } },
    ] } }));
  });
  const sample = busy.getByRole("article", { name: "Hazel wants to open Sample notebook", exact: true });
  await expect(sample.getByRole("button", { name: "Approve once", exact: true })).toBeVisible();
  // Only the review page answers a real task.
  const real = busy.getByRole("article", { name: "Quill needs your approval", exact: true });
  assert.deepEqual(await real.getByRole("button").allInnerTexts(), ["Ask why"]);
  await expect(real.getByRole("link", { name: "Review", exact: true })).toHaveAttribute("href", "/approvals/real-task");
  // Handed-out work counts its steps, without a progress bar.
  const running = busy.getByRole("region", { name: "Running", exact: true });
  await expect(running.getByRole("link", { name: "Write up the price changes Step 2 of 2", exact: true })).toHaveAttribute("href", "/bots/bracken");
  await expect(running.getByRole("progressbar")).toHaveCount(0);
  // Answering the sample moves focus to the next request's Review.
  let answered = false;
  await busy.route(workspace, changed(body => answered ? { ...body, jobs: body.jobs.map(job => job.state === "waiting" ? { ...job, state: "working" } : job) } : body));
  await busy.route(url => url.pathname.startsWith("/v1/hearth/jobs/"), route => { answered = true; return route.fulfill({ json: {} }); });
  await sample.getByRole("button", { name: "Approve once", exact: true }).click();
  await expect(sample).toHaveCount(0);
  await expect(real.getByRole("link", { name: "Review", exact: true })).toBeFocused();
  await busy.context().close();

  // Outside the sample nothing is answered in one click.
  const live = await open(page => page.route(workspace, changed(body => ({ ...body, demo: false }))));
  await live.getByRole("main").getByRole("link", { name: "Review", exact: true }).waitFor();
  await expect(live.getByRole("main").getByRole("button", { name: /Approve|Allow|Deny/ })).toHaveCount(0);
  await live.context().close();

  // Paused checks are said on Home too.
  const paused = await open(page => page.route(workspace, changed(body => ({ ...body, prefs: { ...body.prefs, checksPaused: true } }))));
  await expect(paused.getByText("Automatic source checks paused.")).toBeVisible();
  await paused.context().close();
  assert.equal((await snapshot()).jobs.filter(job => job.state === "waiting").length, 1, "looking at Home answered a request");
});
