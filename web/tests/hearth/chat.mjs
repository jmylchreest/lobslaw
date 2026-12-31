// The lead's chat: a first visit, the composer, replies and saved schedule receipts.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

// A reply only toasts when its conversation is off screen, so the tab is reported hidden while it lands.
async function assertReplyToastClear(page, send) {
  await page.evaluate(() => Object.defineProperty(document, "visibilityState", { configurable: true, get: () => "hidden" }));
  try {
    await send();
    const toast = page.locator(".action-feedback").filter({ hasText: "Bracken replied" });
    await toast.waitFor();
    // It slides in, so measure once it has landed.
    await toast.evaluate(el => Promise.all(el.getAnimations().map(animation => animation.finished)));
    const feedback = await toast.boundingBox(), composer = await page.locator(".composer-reveal").boundingBox();
    assert.ok(feedback.y + feedback.height <= composer.y || feedback.y >= composer.y + composer.height, "reply toast covered the composer or its hint");
  } finally {
    await page.evaluate(() => delete document.visibilityState);
  }
}

await workshop(async ({ browser, origin }) => {
  // A first visit leads with something to try: beside Home the example sits under the greeting, and Fern's request does not outrank it.
  {
    const firstContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const firstPage = await firstContext.newPage();
    await firstPage.goto(origin);
    const opening = firstPage.locator(".opening");
    await expect(opening.getByText("What's on the bench today?")).toBeVisible();
    await expect(opening.getByRole("group", { name: "Suggestions" }).getByRole("button", { name: "Try an example", exact: true })).toBeVisible();
    await expect(opening).not.toContainText("current time");
    // A typed draft hides the chips, so one click cannot replace it.
    const firstMessage = firstPage.getByRole("textbox", { name: "Message" });
    await firstMessage.fill("My own words");
    assert.equal(await firstPage.getByRole("button", { name: "Try an example", exact: true }).count(), 0, "a starter could replace the typed draft");
    await firstMessage.fill("");
    await expect(opening.getByRole("button", { name: "Try an example", exact: true })).toBeVisible();
    const approve = firstPage.getByRole("main").getByRole("button", { name: "Approve once", exact: true });
    await expect(approve).toBeVisible();
    await expect(approve).not.toHaveClass(/\bprimary\b/);
    await firstContext.close();
  }
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const message = page.getByRole("textbox", {name:"Message"});
  await page.goto(origin + "/bots/bracken");
  assert.ok(await button("Send").isDisabled());
  // The composer's shortcuts open New job rather than writing a command.
  const newSchedule = button("New schedule");
  assert.equal(await newSchedule.innerText(), "/schedule");
  assert.equal(await button("New job").innerText(), "/job");
  await newSchedule.click();
  await page.getByRole("heading", { name: "New job", level: 1, exact: true }).waitFor();
  assert.equal(new URL(page.url()).pathname, "/jobs/new");
  await expect(page.getByRole("radio", { name: "Daily", exact: true })).toBeChecked();
  await page.goBack();
  await page.getByRole("textbox", { name: "Message" }).waitFor();
  assert.equal(await page.getByRole("textbox", { name: "Message" }).inputValue(), "");

  const clockReplies = page.getByText(/^It’s \d{2}:\d{2} \(UTC\)\.$/);
  await message.fill("Ask fern to research what time it is right now");
  await assertReplyToastClear(page, async () => {
    await button("Send").click();
    await clockReplies.nth(0).waitFor();
  });
  await message.fill("Why are you looking in them? Just need the time, like the time now");
  await button("Send").click();
  await clockReplies.nth(1).waitFor();
  assert.equal(await page.getByRole("article", { name: "Live job", exact: true }).count(), 0);
  await message.fill("Ask Fern to research air fares for my holiday");
  await button("Send").click();
  await page.getByText(/This workshop is a scripted preview with no model connected\./).waitFor();
  assert.equal(await page.getByRole("article", { name: "Live job", exact: true }).count(), 0);
  // Nothing suggests asking for the time; the answers to first questions are covered by the hearth package's tests.
  assert.equal(await page.getByText(/current time/i).count(), 0, "the sample still suggests asking for the time");
  // The channel list leaves a tablet's chat column narrow, so its actions go under the name; phones move them into the top row.
  for (const width of [760]) {
    await page.setViewportSize({ width, height: 844 });
    const measure = () => page.locator(".hb-room .room-head").evaluate(header => {
      const range = document.createRange();
      range.selectNodeContents(header.querySelector(".meta"));
      const identity = header.querySelector(".grow").getBoundingClientRect();
      const name = header.querySelector("h1");
      // An ellipsis adds a second rect on the same line, so count lines by their tops.
      return { subtitleLines: new Set([...range.getClientRects()].map(rect => Math.round(rect.top))).size,
        actionsTop: header.querySelector(".room-actions").getBoundingClientRect().top, identityBottom: identity.bottom,
        nameShown: identity.width > 0 && name.scrollWidth <= name.clientWidth };
    });
    // The header lays out again after the resize, so wait for it to settle before measuring.
    await expect.poll(async () => (await measure()).nameShown, { message: `chat name hidden or cut off at ${width}px` }).toBe(true);
    const phoneHeader = await measure();
    assert.equal(phoneHeader.subtitleLines, 1, `chat subtitle wrapped at ${width}px`);
    assert.ok(phoneHeader.actionsTop >= phoneHeader.identityBottom, `chat actions squeezed beside the identity at ${width}px`);
  }
  await page.setViewportSize({ width: 390, height: 844 });
  await message.fill("What time is it right now?");
  await assertReplyToastClear(page, () => button("Send").click());
  // The composer's command chips and hint, and flat messages.
  {
    const warmContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const warmPage = await warmContext.newPage();
    const turns = [];
    warmPage.on("request", request => { if (request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns") turns.push(request.url()); });
    const settled = () => warmPage.evaluate(() => fetch("/v1/session").then(response => response.ok));
    await warmPage.goto(origin + "/bots/bracken");
    await warmPage.getByRole("heading", { name: "Bracken", exact: true }).waitFor();
    // The /schedule chip opens a daily New job and sends no draft.
    await warmPage.getByText("Enter to send", { exact: true }).waitFor();
    const composer = warmPage.getByRole("textbox", { name: "Message", exact: true });
    await expect(composer).toHaveAccessibleDescription("Enter to send");
    await composer.fill("check this week's prices");
    await warmPage.getByRole("button", { name: "New schedule", exact: true }).click();
    await warmPage.waitForURL(url => url.pathname === "/jobs/new");
    await expect(warmPage.getByRole("radio", { name: "Daily", exact: true })).toBeChecked();
    assert.ok(await settled());
    assert.deepEqual(turns, [], "the /schedule chip sent the draft");
    // The /job chip opens New job, sends nothing and leaves the draft as it was.
    await warmPage.goto(origin + "/bots/bracken");
    await composer.fill("check this week's prices");
    await warmPage.getByRole("button", { name: "New job", exact: true }).click();
    await warmPage.waitForURL(origin + "/jobs/new");
    const jobText = warmPage.getByRole("textbox", { name: "What needs doing?", exact: true });
    await expect(jobText).toBeFocused();
    await expect(jobText).toHaveValue("");
    await expect(warmPage.getByRole("radio", { name: "Anyone", exact: true })).toBeChecked();
    await expect(warmPage.getByRole("radio", { name: "Now", exact: true })).toBeChecked();
    await warmPage.goBack();
    await expect(composer).toHaveValue("check this week's prices");
    assert.ok(await settled());
    assert.deepEqual(turns, [], "the /job chip sent the draft");
    // "/job" typed in the composer opens New job with the rest, and the reader's draft goes with it.
    await composer.fill("/job check this week's prices");
    await warmPage.keyboard.press("Enter");
    await warmPage.waitForURL(origin + "/jobs/new");
    await expect(jobText).toHaveValue("check this week's prices");
    await warmPage.goBack();
    await expect(composer).toHaveValue("");
    // Leaving keeps what was typed for the next time New job opens.
    await warmPage.keyboard.press("Control+k");
    await warmPage.getByRole("combobox", { name: "Search or ask anything", exact: true }).fill("new job");
    await expect(warmPage.getByRole("option", { name: "New job", exact: true })).toHaveAttribute("aria-selected", "true");
    await warmPage.keyboard.press("Enter");
    await expect(jobText).toHaveValue("check this week's prices");
    await expect(jobText).toBeFocused();
    assert.deepEqual(turns, [], "the /job command was sent as chat");
    await warmPage.goto(origin + "/bots/bracken");
    await composer.waitFor();
    // Messages are flat: no bubble, the sender's name and a tabular time above the text, for the reader and for the hob.
    await composer.fill("hello");
    await warmPage.keyboard.press("Enter");
    const reply = warmPage.locator(".msg:not(.me)").filter({ hasText: /You.re in the sample workshop/ });
    await reply.waitFor({ timeout: 20_000 });
    const mine = warmPage.locator(".msg.me").filter({ hasText: "hello" }).last();
    assert.equal(turns.length, 1);
    for (const [message, who] of [[mine, "your message"], [reply, "Bracken's reply"]]) {
      const time = message.locator(".from time");
      await expect(time).toHaveAttribute("datetime", /^\d{4}-\d{2}-\d{2}T/);
      assert.equal(await time.evaluate(el => getComputedStyle(el).fontVariantNumeric), "tabular-nums", `${who} has no tabular time`);
    }
    await expect(warmPage.locator(".msg .bubble")).toHaveCount(0);
    await warmContext.close();
  }
  // Drive the real chat UI against saved receipt records. Real scheduler
  // writes and ownership are exercised by the Go integration test.
  const receiptPage = await browser.newPage({ viewport: { width: 390, height: 844 }, serviceWorkers: "block", timezoneId: "UTC" });
  const transcriptEnd = new Date(Date.now() - 10_000).toISOString();
  const savedRequest = "Set a stretch reminder and a weekly review.";
  const savedReply = "The reminder and routine are saved.";
  const laterRequest = "Now show me the workshop files.";
  await receiptPage.route("**/v1/bots/bracken/sessions", route => route.fulfill({ json: {
    sessions: [{ id: "bot:bracken", updated_at: transcriptEnd }],
  } }));
  await receiptPage.route(/\/v1\/sessions\/bot(?:%3A|:)bracken\?chat=1$/i, route => route.fulfill({ json: {
    messages: [
      { seq: "1", role: "user", content: savedRequest, turn_id: "saved-turn" },
      { seq: "2", role: "assistant", content: savedReply, turn_id: "saved-turn" },
      { seq: "3", role: "user", content: laterRequest, turn_id: "later-turn" },
      { seq: "4", role: "assistant", content: "The files are ready to review.", turn_id: "later-turn" },
    ],
  } }));
  // The records look newer than the entire transcript. Only the durable
  // turn association can put them before the later exchange.
  const receipts = [
    { id: "reminder", kind: "once", status: "pending", turn_id: "saved-turn", title: "Time to stretch", created_at: new Date().toISOString(), due_at: new Date(Date.now() + 60_000).toISOString() },
    { id: "routine", kind: "recurring", status: "scheduled", turn_id: "saved-turn", title: "Weekly review", created_at: new Date().toISOString(), next_run: new Date(Date.now() + 300_000).toISOString(), schedule: "CRON_TZ=UTC */5 * * * *" },
  ];
  await receiptPage.route(url => url.pathname === "/v1/bots/bracken/schedule-receipts", async route => {
    if (route.request().method() === "DELETE" && new URL(route.request().url()).searchParams.get("id") === "reminder") {
      receipts[0].status = "cancelled";
      return route.fulfill({ status: 204 });
    }
    return route.fulfill({ json: { receipts } });
  });
  await receiptPage.route("**/v1/bots/bracken/routines", async route => {
    assert.deepEqual(route.request().postDataJSON(), { id: "routine", enabled: false });
    receipts[1].status = "paused";
    return route.fulfill({ status: 204 });
  });
  await receiptPage.goto(origin + "/bots/bracken");
  const once = receiptPage.getByRole("article", { name: "One-time reminder receipt", exact: true });
  const routine = receiptPage.getByRole("article", { name: "Recurring routine receipt", exact: true });
  async function assertReceiptOrder() {
    const timeline = receiptPage.getByText(savedRequest, { exact: true })
      .or(receiptPage.getByText(savedReply, { exact: true }))
      .or(once).or(routine).or(receiptPage.getByText(laterRequest, { exact: true }));
    await timeline.last().waitFor();
    await receiptPage.getByText(laterRequest, { exact: true }).waitFor();
    const order = await timeline.evaluateAll(els => els.map(el => el.getAttribute("aria-label") || el.textContent.trim()));
    assert.equal(order.length, 5);
    assert.deepEqual(order.slice(0, 2), [savedRequest, savedReply]);
    assert.deepEqual(new Set(order.slice(2, 4)), new Set(["One-time reminder receipt", "Recurring routine receipt"]));
    assert.equal(order[4], laterRequest);
  }
  await once.getByText("Once", { exact: true }).waitFor();
  assert.equal(await once.locator("time").getAttribute("datetime"), receipts[0].due_at);
  await routine.getByText("Every 5 minutes (UTC)", { exact: true }).waitFor();
  assert.equal(await routine.locator("time").getAttribute("datetime"), receipts[1].next_run);
  await assertReceiptOrder();
  await once.getByRole("button", { name: "Cancel: Time to stretch" }).click();
  await routine.getByRole("button", { name: "Pause: Weekly review" }).click();
  await receiptPage.reload();
  await once.getByText("Cancelled", { exact: true }).waitFor();
  await routine.getByText("Paused", { exact: true }).waitFor();
  await assertReceiptOrder();
  assert.equal(await routine.locator("time").count(), 0);
  assert.ok(await routine.evaluate(el => el.getBoundingClientRect().right <= innerWidth));
  await receiptPage.close();

  // Zoomed in, the page scrolls so the message box has room above the menu.
  for (const viewport of [{ width: 320, height: 256 }, { width: 360, height: 225 }, { width: 844, height: 170 }]) {
    const size = `${viewport.width}x${viewport.height}`;
    const short = await browser.newPage({ viewport, serviceWorkers: "block", timezoneId: "UTC" });
    await short.goto(origin + "/bots/bracken");
    const box = short.getByRole("main").getByRole("textbox");
    await box.focus();
    await short.keyboard.type("hello");
    const send = short.getByRole("button", { name: "Send", exact: true });
    const inSight = control => control.evaluate(el => {
      const { x, y, width, height } = el.getBoundingClientRect();
      return [.2, .8].every(down => el.contains(document.elementFromPoint(x + width / 2, y + height * down)));
    });
    await expect.poll(() => inSight(box), `the message box is covered at ${size}`).toBe(true);
    await send.focus();
    await expect.poll(() => inSight(send), `Send is covered at ${size}`).toBe(true);
    const room = await short.locator(".thread").evaluate(el => el.clientHeight);
    assert.ok(room >= 120, `messages get ${room}px at ${size}`);
    await short.context().setOffline(true);
    await short.locator(".pwa-status").waitFor();
    for (const control of [box, send]) {
      await control.focus();
      await expect.poll(() => inSight(control), `the offline notice covers the chat at ${size}`).toBe(true);
    }
    await short.close();
  }

  // On a phone the words get the whole width, with the buttons beneath.
  for (const [width, path] of [[390, "/bots/bracken"], [320, "/bots/bracken"], [390, "/threads/support-report"]]) {
    const phone = await browser.newPage({ viewport: { width, height: 740 }, serviceWorkers: "block", timezoneId: "UTC", hasTouch: true, isMobile: true });
    await phone.goto(origin + path);
    const words = phone.locator(".composer textarea"), send = phone.locator(".composer-send");
    await words.fill("Could you compare the three broadband quotes and tell me which one is cheapest over two years?");
    const [box, text, button] = [await phone.locator(".composer-in").boundingBox(), await words.boundingBox(), await send.boundingBox()];
    assert.ok(text.width >= box.width - 4, `the words get ${text.width}px of ${box.width}px at ${width}px on ${path}`);
    assert.ok(button.y >= text.y + text.height && button.x + button.width <= box.x + box.width, `Send is out of place at ${width}px on ${path}`);
    assert.ok(await words.evaluate(el => el.scrollHeight <= el.clientHeight + 1), `the message is cut off at ${width}px on ${path}`);
    await phone.close();
  }

  // On its side or sharing the screen, a phone still shows the whole message box.
  for (const viewport of [{ width: 667, height: 375 }, { width: 375, height: 400 }]) {
    const side = await browser.newPage({ viewport, serviceWorkers: "block", timezoneId: "UTC" });
    await side.goto(origin + "/bots/bracken");
    await side.locator(".composer-send").waitFor();
    await expect.poll(() => side.evaluate(() => {
      const bar = document.querySelector(".hb-tabbar")?.getBoundingClientRect().top ?? innerHeight;
      return Math.max(0, document.querySelector(".composer-in").getBoundingClientRect().bottom - bar);
    }), `the message box is not all in sight at ${viewport.width}x${viewport.height}`).toBe(0);
    await side.close();
  }

  // A keyboard that shrinks the page leaves the box in sight.
  {
    const typing = await browser.newPage({ viewport: { width: 360, height: 740 }, serviceWorkers: "block", timezoneId: "UTC", hasTouch: true, isMobile: true });
    await typing.goto(origin + "/bots/bracken");
    const box = typing.getByRole("main").getByRole("textbox");
    await box.tap();
    for (const height of [420, 330, 300]) {
      await typing.setViewportSize({ width: 360, height: 740 });
      await typing.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
      await typing.setViewportSize({ width: 360, height });
      await expect.poll(async () => {
        const [field, bar] = [await box.boundingBox(), await typing.locator(".hb-tabbar").boundingBox()];
        return field.y >= 0 && field.y + field.height <= bar.y + 1;
      }, `the box is covered with ${height}px left`).toBe(true);
    }
    await typing.close();
  }
});
