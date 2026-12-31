// A job's own thread, work started in chat, and saving a job as a skill or schedule.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertTapArea, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const link = (name) => page.getByRole("link", { name, exact: true });
  const longBrief = "Summarise the support queue. " + "手順".repeat(1600) + " Keep the closing constraint.";
  const workspaceSource = url => url.pathname === "/v1/hearth";
  await page.route(workspaceSource, async route => {
    const response = await route.fetch();
    const snapshot = await response.json();
    snapshot.canSaveSkill = true;
    snapshot.jobs = snapshot.jobs.map(job => job.id === "support-report" ? { ...job, outcome: longBrief } : job);
    await route.fulfill({ response, json: snapshot });
  });
  await page.route("**/v1/hearth/teach-skill/support-report", async route => {
    assert.equal(route.request().postDataJSON().steps, "Check each source and cite it.");
    await route.fulfill({ json: { id: "skill:example", reviewPath: "/learned" } });
  });
  await page.goto(origin + "/jobs/support-report");
  await button("Save as a skill").click();
  const draft = page.getByLabel("Reusable steps");
  assert.ok((await draft.inputValue()).endsWith(longBrief));
  await page.getByRole("alert").filter({ hasText: /Shorten these instructions/ }).waitFor();
  assert.ok(await button("Save skill draft").isDisabled());
  await draft.fill("Check each source and cite it.");
  await button("Save skill draft").click();
  await page.waitForURL(origin + "/learned");
  await page.goto(origin + "/jobs/support-report");
  await link("Save as a routine").click();
  const routineDraft = await page.getByLabel("The job", { exact: true }).inputValue();
  assert.equal(routineDraft, longBrief);
  assert.ok(await page.getByRole("radio", { name: /^Pip/ }).isChecked());

  // A job thread: Fern's job opens from the channel list, its request opens the review drawer, and a reply goes to Fern with the job and decides nothing.
  {
    const threadContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const threadTask = { id: "thread-task", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: new Date().toISOString(),
      operation: { action: "tool:web_fetch", resource: "https://example.com/tariffs", summary: "Open the tariffs page", grantable: true, labels: ["network"] } };
    const decided = [], turns = [];
    await threadContext.route("**/v1/task-approvals?**", route => route.fulfill({ json: { records: [threadTask] } }));
    await threadContext.route(url => url.pathname === "/v1/task-approvals/thread-task", route => route.fulfill({ json: { record: threadTask } }));
    await threadContext.route("**/v1/task-approvals/thread-task/decide", route => { decided.push(route.request().url()); return route.fulfill({ status: 409, json: { error: "not here" } }); });
    const threadPage = await threadContext.newPage();
    threadPage.on("request", request => {
      const path = new URL(request.url()).pathname;
      if (request.method() === "POST" && path === "/v1/chat-turns") turns.push(request.postDataJSON());
      if (request.method() === "POST" && /^\/v1\/hearth\/jobs\/[^/]+$/.test(path)) decided.push(path);
    });
    await threadPage.goto(origin + "/bots/bracken");
    const job = await threadPage.evaluate(() => fetch("/v1/hearth/jobs", { method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ request: "thread-sample", title: "Tariff scan", outcome: "Compare the tariffs [sample approval]", bot: "fern", team: "hollow", context: "", formats: [] }) }).then(r => r.ok ? r.json() : undefined));
    assert.ok(job?.id, "could not give Fern a job");
    threadTask.createdAt = new Date().toISOString();
    // The preview only pauses on its own notebook, so its snapshot names the real task routed above for this job.
    await threadContext.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch();
      const body = await response.json();
      for (const j of body.jobs ?? []) if (j.id === job.id && j.state === "waiting") j.task = threadTask.id;
      await route.fulfill({ response, json: body });
    });
    const snapshot = () => threadPage.evaluate(() => fetch("/v1/hearth").then(response => response.json()));
    const threadRow = threadPage.getByRole("navigation", { name: "Conversations", exact: true }).getByRole("group", { name: "Job threads", exact: true }).locator(`a[href="/threads/${job.id}"]`);
    await expect(threadRow).toHaveClass(/\battention\b/, { timeout: 30_000 });
    await expect(threadRow.locator(".sr-only")).toHaveText(", needs you, 1 request");
    await threadRow.click();
    await threadPage.waitForURL(`${origin}/threads/${job.id}`);
    await expect(threadRow).toHaveAttribute("aria-current", "page");
    await expect(threadPage.getByRole("navigation", { name: "Sections", exact: true }).getByRole("link", { name: "Home", exact: true }), "a job thread left no section lit").toHaveClass(/\bactive\b/);
    const main = threadPage.getByRole("main");
    await main.getByRole("heading", { name: "Tariff scan", level: 1, exact: true }).waitFor();
    const number = await threadRow.locator(".hb-thread-number").textContent();
    await expect(main.locator(".room-head .hb-thread-id")).toHaveText(number);
    await expect(threadPage).toHaveTitle(/^\(\d+\) Tariff scan · Hob$/);
    // The request reads first, then who took it, then the request waiting on you, named by the job it belongs to.
    const request = main.getByRole("region", { name: "Fern needs your approval", exact: true });
    await request.waitFor();
    await expect(request.locator(".hb-request-context")).toHaveText(`in ${number}`);
    assert.deepEqual(await request.getByRole("button").allInnerTexts(), ["Review", "Ask Fern why"]);
    const order = () => main.locator(".thread-in .col > *").evaluateAll(entries => entries.map(entry => entry.matches(".hb-request") ? "request" : entry.matches(".hb-thread-event") ? "event" : entry.matches(".msg.me") ? "me" : "hob"));
    assert.deepEqual(await order(), ["me", "event", "request"]);
    await expect(main.locator(".thread-in .msg.me").first()).toContainText("Compare the tariffs");
    // Review opens the drawer from the thread, and closing it returns to Review.
    const review = request.getByRole("button", { name: "Review", exact: true });
    await review.click();
    const drawer = threadPage.getByRole("dialog", { name: "Fern needs your approval", exact: true });
    await drawer.getByText("tool:web_fetch https://example.com/tariffs", { exact: true }).waitFor();
    await threadPage.keyboard.press("Escape");
    await drawer.waitFor({ state: "detached" });
    assert.ok(await review.evaluate(el => el === document.activeElement), "focus did not return to Review in the thread");
    // A reply goes to Fern with the job attached, shows in the thread, is recorded on the job, and Fern's answer follows it.
    const box = main.getByRole("textbox", { name: "Message Fern about this job", exact: true });
    await expect(box).toHaveAttribute("placeholder", "Message Fern about this job");
    await box.fill("Which tariffs are in scope?");
    await main.getByRole("button", { name: "Send", exact: true }).click();
    await expect.poll(() => turns.length, { message: "the reply was not sent" }).toBe(1);
    assert.deepEqual([turns[0].bot, turns[0].message, turns[0].job], ["fern", "Which tariffs are in scope?", job.id]);
    await expect.poll(async () => (await snapshot()).jobs.find(j => j.id === job.id)?.replies?.map(r => r.id), { message: "the job did not record the reply" }).toEqual([turns[0].id]);
    await main.locator(".composer-hint").filter({ hasText: /^Enter to send/ }).waitFor({ timeout: 30_000 });
    await main.locator(".thread-in .msg:not(.me)").filter({ hasText: "This workshop is a scripted preview with no model connected." }).waitFor();
    assert.deepEqual(await order(), ["me", "event", "request", "me", "hob"]);
    await expect(main.locator(".thread-in .msg.me").last()).toContainText("Which tariffs are in scope?");
    await assertHobAccessibility(threadPage);
    // A reply that stops for confirmation points to Fern's chat, where the prompt is, and never shows the prompt here.
    let confirmTurn;
    const confirming = async route => {
      const request = route.request(), id = new URL(request.url()).pathname.split("/")[3];
      if (request.method() === "POST") confirmTurn = request.postDataJSON().id;
      else if (!id || id !== confirmTurn) return route.fallback();
      const response = await route.fetch();
      const turn = await response.json();
      await route.fulfill({ response, json: { ...turn, state: "waiting", event: "needs_confirmation", data: { promptId: "confirm-1", reason: "Open the tariffs page" }, updated_at: new Date().toISOString() } });
    };
    const turnPaths = url => /^\/v1\/chat-turns(\/[^/]+)?$/.test(url.pathname);
    await threadContext.route(turnPaths, confirming);
    await box.fill("Can you check the March tariffs too?");
    await main.getByRole("button", { name: "Send", exact: true }).click();
    const confirmLink = main.getByRole("link", { name: "Fern needs you to confirm in its chat", exact: true });
    await expect(confirmLink).toHaveAttribute("href", "/bots/fern");
    await expect(main.getByText("Open the tariffs page", { exact: true })).toHaveCount(0);
    await expect(main.getByText("Replying…", { exact: true })).toHaveCount(0);
    await threadContext.unroute(turnPaths, confirming);
    await main.locator(".composer-hint").filter({ hasText: /^Enter to send/ }).waitFor({ timeout: 30_000 });
    await expect(confirmLink).toHaveCount(0);
    // Replying and reviewing answered nothing: the request still waits.
    await request.getByRole("button", { name: "Review", exact: true }).waitFor();
    assert.deepEqual(decided, [], "the job thread decided a request");
    // All jobs lists this job among the open ones.
    await threadPage.getByRole("group", { name: "Job threads", exact: true }).getByRole("link", { name: "All jobs", exact: true }).click();
    await threadPage.getByRole("heading", { name: "All jobs", level: 1, exact: true }).waitFor();
    await expect(main.getByRole("region", { name: "Open", exact: true }).locator(`a[href="/threads/${job.id}"]`)).toBeVisible();
    await threadContext.close();
    // On a touch screen wide enough for the channel list, each job thread row takes a 44px tap.
    const tabletContext = await browser.newContext({ viewport: { width: 900, height: 900 }, hasTouch: true, isMobile: true, serviceWorkers: "block", timezoneId: "UTC" });
    const tablet = await tabletContext.newPage();
    await tablet.goto(origin + "/bots/bracken");
    assert.ok(await tablet.evaluate(() => matchMedia("(pointer: coarse)").matches), "the tablet did not report a coarse pointer");
    const tabletRows = tablet.getByRole("group", { name: "Job threads", exact: true });
    await tabletRows.locator(`a[href="/threads/${job.id}"]`).waitFor();
    for (const row of await tabletRows.locator(".hb-thread-row").all()) await assertTapArea(`The job thread row "${await row.locator(".hb-thread-title").textContent()}"`, row);
    await tabletContext.close();
  }

  // Work started in chat: while the lead's own turn runs, its thread offers no Stop, names who is busy, and Team opens the thread.
  {
    const workContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const workPage = await workContext.newPage();
    const stops = [];
    let exampleTurn;
    workPage.on("request", request => {
      const path = new URL(request.url()).pathname;
      if (request.method() === "DELETE" && path.startsWith("/v1/chat-turns")) stops.push(path);
      if (request.method() === "POST" && path === "/v1/chat-turns") exampleTurn ??= request.postDataJSON().id;
    });
    // Until the checks are done, responses read as if the example were still running, so the lead's turn stays busy throughout; nothing is held.
    let released = false;
    const running = url => url.pathname === "/v1/activity" || /^\/v1\/chat-turns(\/[^/]+)?$/.test(url.pathname);
    await workContext.route(running, async route => {
      if (route.request().method() !== "GET") return route.fallback();
      const response = await route.fetch();
      const body = await response.json().catch(() => undefined);
      if (body === undefined || released || !exampleTurn) return body === undefined ? route.fulfill({ response }) : route.fulfill({ response, json: body });
      const turn = body.turn ?? body;
      if (turn?.id === exampleTurn && turn.state !== "running") Object.assign(turn, { state: "running", event: undefined, data: {} });
      for (const item of body.items ?? []) if (item.origin_turn_id === exampleTurn && item.status === "done") { item.status = "claimed"; delete item.completed_at; }
      await route.fulfill({ response, json: body });
    });
    await workPage.goto(origin + "/bots/bracken");
    await workPage.getByRole("textbox", { name: "Message", exact: true }).fill(await workPage.evaluate(() => fetch("/v1/hearth").then(response => response.json()).then(snapshot => snapshot.chatExample)));
    await workPage.getByRole("main").getByRole("button", { name: "Send", exact: true }).click();
    await expect.poll(() => exampleTurn, { message: "the example was not sent" }).toBeTruthy();
    // The thread is reached through All jobs, without reloading the chat.
    await workPage.getByRole("group", { name: "Job threads", exact: true }).getByRole("link", { name: "All jobs", exact: true }).click();
    await workPage.getByRole("heading", { name: "All jobs", level: 1, exact: true }).waitFor();
    const workRow = workPage.getByRole("main").getByRole("region", { name: "Open", exact: true }).locator(`a[href="/threads/${exampleTurn}"]`);
    await workRow.waitFor({ timeout: 30_000 });
    // Work started in chat isn't a Hearth job, so it has no number: the row and header carry the title alone.
    await expect(workRow.locator(".hb-thread-number")).toHaveCount(0);
    await workRow.click();
    await workPage.waitForURL(`${origin}/threads/${exampleTurn}`);
    const workMain = workPage.getByRole("main");
    await workMain.getByRole("textbox", { name: "Message Bracken about this job", exact: true }).waitFor();
    await expect(workMain.locator(".room-head .hb-thread-id")).toHaveCount(0);
    await expect(workMain.locator(".composer-hint")).toHaveText("Bracken is busy. You can reply when it finishes.");
    await expect(workMain.getByRole("button", { name: "Send", exact: true })).toBeDisabled();
    await expect(workMain.getByRole("button", { name: "Stop response", exact: true })).toHaveCount(0);
    await assertHobAccessibility(workPage);
    // A phone hides the composer's hint, so the line above the box says who is busy.
    await workPage.setViewportSize({ width: 390, height: 844 });
    await expect(workMain.locator(".hb-thread-busy")).toBeVisible();
    await expect(workMain.locator(".hb-thread-route")).toBeHidden();
    await expect(workMain.getByRole("button", { name: "Stop response", exact: true })).toHaveCount(0);
    await workPage.setViewportSize({ width: 1440, height: 950 });
    // Team: a hob working on a step the lead handed out opens this thread rather than the chat.
    await workPage.getByRole("navigation", { name: "Sections", exact: true }).getByRole("link", { name: "Team", exact: true }).click();
    await workPage.getByRole("heading", { name: "Your team", level: 1, exact: true }).waitFor();
    const handedCards = workPage.locator(".hb-team-card.working").filter({ has: workPage.getByRole("heading", { name: /^(Fern|Pip)$/ }) });
    await expect.poll(() => handedCards.getByRole("link", { name: "Open job thread", exact: true }).evaluateAll(links => links.map(link => link.getAttribute("href"))), { message: "no working hob's card opened the chat work's thread", timeout: 15_000 })
      .toContain(`/threads/${exampleTurn}`);
    await expect(handedCards.getByRole("link", { name: /^Watch (Fern|Pip) work$/ })).toHaveCount(0);
    assert.deepEqual(stops, [], "the chat work's thread stopped the lead's turn");
    released = true;
    await workContext.unrouteAll({ behavior: "ignoreErrors" });
    await workContext.close();
  }
});
