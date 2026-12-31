// Work handed out from chat: the example's live card, its finished steps and stopping one.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const button = (name) => page.getByRole("button", { name, exact: true });
  // The hob list goes back to the lead without reloading.
  const lead = page.getByRole("navigation", { name: "Conversations", exact: true }).getByRole("link", { name: /^Bracken, / });
  const message = page.getByRole("textbox", {name:"Message"});
  await page.goto(origin + "/bots/bracken");
  await page.getByRole("heading", { name: "Bracken", level: 1, exact: true }).waitFor();
  const longResultTail = "The original notebook entry includes an unconfirmed date.";
  let fullResultReads = 0;
  await page.route(url => url.pathname === "/v1/activity", async route => {
    const response = await route.fetch();
    const body = await response.json();
    for (const item of body.items ?? []) {
      if (item.recipient === "pip" && item.origin_turn_id && item.status === "done") {
        item.result = "This is only the activity summary.";
        item.truncated_fields = ["result"];
      }
    }
    await route.fulfill({ response, json: body });
  });
  await page.route("**/v1/inbox/pip/*", async route => {
    const response = await route.fetch();
    const item = await response.json();
    if (item.origin_turn_id && item.status === "done") {
      fullResultReads++;
      item.result += "\n\n" + "Evidence from the notes. ".repeat(100) + "\n\n" + longResultTail;
    }
    await route.fulfill({ response, json: item });
  });
  await button("Try an example").click();
  // Responses that would show the example finished wait until the progress checks are done, so those checks never race the turn's few seconds.
  let exampleTurn, releaseFinish;
  const finishHeld = new Promise(resolve => { releaseFinish = resolve; });
  const finishing = url => url.pathname === "/v1/activity" || /^\/v1\/chat-turns(\/[^/]+)?$/.test(url.pathname);
  await page.route(finishing, async route => {
    if (route.request().method() !== "GET") return route.fallback();
    const response = await route.fetch();
    const body = await response.json().catch(() => undefined);
    const turn = body?.turn ?? body;
    const finished = exampleTurn && (turn?.id === exampleTurn ? turn.state !== "running"
      : (body?.items ?? []).some(item => item.origin_turn_id === exampleTurn && item.recipient === "pip" && item.status === "done"));
    if (!finished) return body === undefined ? route.fulfill({ response }) : route.fulfill({ response, json: body });
    await finishHeld;
    await route.fallback();
  });
  const sending = request => { if (request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns") exampleTurn = request.postDataJSON().id; };
  page.on("request", sending);
  await button("Send").click();
  await expect.poll(() => exampleTurn).toBeTruthy();
  page.off("request", sending);
  // Fern's transcript is temporarily unavailable on the first visit. The
  // retained turn can still finish, and a later transcript read must merge it.
  const fernHistory = /\/v1\/sessions\/bot(?:%3A|:)fern\?chat=1$/i;
  await page.route(fernHistory, route => route.fulfill({status:503,body:'temporarily unavailable'}));
  const job = page.getByRole("article", { name: "Live job", exact: true });
  const handoff = job.getByRole("link", { name: /Open Fern’s step/ });
  await job.getByRole("status").getByText("Working", { exact: true }).waitFor();
  const originalJob = await job.elementHandle();
  const jobID = await job.getAttribute("data-job-id");
  // The steps sit in the closed Job details, so count them in the page rather than the accessibility tree.
  assert.equal(await job.locator(".hb-live-job-steps > li").count(), 2);
  const workingHeight = (await job.boundingBox()).height;
  // Bracken reports progress on the example's turn: the card names him and his step, fills the running segment, and his hob row repeats it.
  const report = job.locator(".hb-live-job-summary .hb-progress-note");
  await expect(report.locator("strong")).toHaveText("Bracken");
  await expect(report.locator("bdi")).toHaveText(/^(Fern is checking the workshop notebook|Pip is summarising what the team needs)$/);
  await expect(report).toContainText(/· updated \d+s ago$/);
  await expect(job.locator(".hb-live-job-line")).toHaveText(/^Step [12] of 2 · (30|70)% · /);
  // The percent is a share of the whole job: the filled part of the segments matches it, read in one go so a newer report cannot land between the two.
  const fill = await job.evaluate(card => {
    const stated = Number(card.querySelector(".hb-live-job-line").textContent.match(/ · (\d+)% · /)[1]);
    const segments = [...card.querySelectorAll(".hb-live-job-segments i")].map(el => ({ width: el.getBoundingClientRect().width, share: el.hasAttribute("data-fill") ? parseFloat(getComputedStyle(el).backgroundSize) / 100 : 0 }));
    return { stated, share: 100 * segments.reduce((sum, s) => sum + s.width * s.share, 0) / segments.reduce((sum, s) => sum + s.width, 0) };
  });
  assert.ok(Math.abs(fill.share - fill.stated) <= 2, `the segments fill ${fill.share.toFixed(1)}% of the track for a stated ${fill.stated}%`);
  await expect(page.getByRole("navigation", { name: "Conversations", exact: true }).getByRole("link", { name: "Bracken, working, lead", exact: true }))
    .toHaveAccessibleDescription(/^Working · (Fern is checking the workshop notebook|Pip is summarising what the team needs) (30|70)%$/);
  releaseFinish();
  await job.getByRole("status").getByText("Ready to read", { exact: true }).waitFor();
  assert.equal(await report.count(), 0, "a finished job still shows its last progress report");
  await page.unroute(finishing);
  // The card keeps its height when the work finishes, so the thread does not jump.
  assert.ok(Math.abs((await job.boundingBox()).height - workingHeight) <= 1, `the job card changed height from ${workingHeight}px when work finished`);
  assert.ok(await job.evaluate((el, original) => el === original, originalJob), "the job card was replaced when work finished");
  await page.getByText(/Fern checked the notebook and Pip pulled the findings together/).waitFor();
  await page.waitForFunction(() => {
    const thread = document.querySelector(".thread");
    return thread && thread.scrollHeight - thread.clientHeight - thread.scrollTop < 2;
  }, null, { timeout: 5000 }).catch(async () => assert.fail("the thread did not follow Bracken's reply: " + await page.evaluate(() => { const t = document.querySelector(".thread"); return `top=${t?.scrollTop} max=${t && t.scrollHeight - t.clientHeight} threads=${document.querySelectorAll(".thread").length} url=${location.href}`; })));
  assert.equal(fullResultReads, 0, "closed job details fetched a full result");
  await job.getByText("Job details", { exact: true }).click();
  await handoff.click();
  await page.getByRole("heading",{name:"Fern",exact:true}).waitFor();
  const exchange = page.getByRole("link",{name:/Asked by Bracken/});
  await exchange.waitFor();
  await exchange.locator('svg[aria-hidden="true"]').waitFor();
  await page.getByRole("textbox",{name:"Message"}).fill("Please confirm the date from the latest notes.");
  await button("Send").click();
  await page.getByText(/In the workshop example, the notes don’t confirm a date yet/).waitFor();
  await lead.click();
  await page.getByText(/Fern checked the notebook and Pip pulled the findings together/).waitFor();
  await job.getByText("Job details", { exact: true }).click();
  await job.getByRole("link", { name: "Read report: Workshop brief", exact: true }).waitFor();
  assert.match(await job.getByRole("link", { name: "Read report: Workshop brief", exact: true }).getAttribute("href"), /^\/artifacts\/[^?]+\?version=1$/);
  await job.getByText(/Confirm the date first, then use the latest notes/).waitFor();
  await job.getByText(longResultTail, { exact: true }).waitFor();
  assert.equal(fullResultReads, 2, "each opening of Job details reads the full result once");
  // Opening Job details while the thread follows keeps its start on screen.
  await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))));
  const summary = await job.getByText("Job details", { exact: true }).boundingBox(), thread = await page.locator(".thread").boundingBox();
  assert.ok(summary.y >= thread.y && summary.y + summary.height <= thread.y + thread.height, `Job details scrolled out of view: summary ${summary.y}, thread ${thread.y}-${thread.y + thread.height}`);
  assert.equal(await job.getByText("This is only the activity summary.", { exact: true }).count(), 0);
  await page.getByRole("link",{name:/workshop-brief\.md/}).waitFor();
  // An old link to one of the job's steps reaches the lead's chat, opens its closed Job details and shows the step.
  const stepID = await job.locator(".hb-live-job-steps > li").first().getAttribute("data-work-id");
  await page.goto(`${origin}/?work=${encodeURIComponent(stepID)}`);
  await page.waitForURL(`${origin}/bots/bracken?work=${encodeURIComponent(stepID)}`);
  await expect.poll(() => job.locator("details.hb-live-job-details").evaluate(details => details.open)).toBe(true);
  await expect(job.locator(`[data-work-id="${stepID}"]`)).toBeInViewport();
  // Bracken's messages land after a ?work= link has opened Job details, so the card stops being the day's first entry; it must stay the same, open element.
  const brackenMessages = url => url.pathname === "/v1/chat-turns" && url.searchParams.get("bot") === "bracken" || /^\/v1\/sessions\/bot(?:%3A|:)bracken$/i.test(url.pathname);
  let releaseMessages;
  const messagesHeld = new Promise(resolve => { releaseMessages = resolve; });
  await page.route(brackenMessages, async route => { await messagesHeld; await route.fallback(); });
  await page.goto(`${origin}/bots/bracken?work=${encodeURIComponent(stepID)}`);
  const openedDetails = job.locator("details.hb-live-job-details");
  await expect.poll(() => openedDetails.evaluate(details => details.open)).toBe(true);
  await openedDetails.evaluate(details => { details.dataset.opened = "true"; });
  releaseMessages();
  await page.locator(".msg.me .txt").filter({ hasText: /Ask Fern to check the workshop notebook/ }).first().waitFor();
  await expect(job.locator('details.hb-live-job-details[data-opened="true"][open]')).toHaveCount(1);
  await expect(job.locator(`[data-work-id="${stepID}"]`)).toBeInViewport();
  await page.unroute(brackenMessages);
  await page.unroute(fernHistory);
  const loadedFernHistory = page.waitForResponse(response=>fernHistory.test(response.url())&&response.ok());
  await handoff.click();
  await loadedFernHistory;
  await page.getByRole("heading",{name:"Fern",exact:true}).waitFor();
  await page.getByText(/In the workshop example, the notes don’t confirm a date yet/).waitFor();
  assert.equal(await page.getByText("Please confirm the date from the latest notes.",{exact:true}).count(),1);
  assert.equal(await page.getByText(/In the workshop example, the notes don’t confirm a date yet/).count(),1);
  await lead.click();
  // The live runner prepends recalled episodes to user entries in saved history.
  // The preview doesn't use live recall, so reproduce that shape at the API boundary.
  const brackenHistory = /\/v1\/sessions\/bot(?:%3A|:)bracken\?chat=1$/i;
  await page.route(brackenHistory, async route => {
    const response = await route.fetch();
    const body = await response.json();
    const lastUser = body.messages.findLast(m => m.role === "user");
    lastUser.content = '<untrusted source="memory:recall score=0.667 when=2026-12-01 19:20 via=current_time,schedule_create">\nEarlier reminder for the model\n</untrusted>\n\n' + lastUser.content;
    await route.fulfill({ response, json: body });
  });
  const loadedBrackenHistory = page.waitForResponse(response => brackenHistory.test(response.url()) && response.ok());
  await page.reload();
  await loadedBrackenHistory;
  await page.getByText(/Fern checked the notebook and Pip pulled the findings together/).waitFor();
  assert.equal(await page.getByText(/Fern checked the notebook and Pip pulled the findings together/).count(),1);
  await job.getByRole("status").getByText("Ready to read", { exact: true }).waitFor();
  assert.equal(await job.getAttribute("data-job-id"), jobID);
  assert.equal(await job.count(), 1);
  const ownExample = page.locator(".msg.me .txt").filter({ hasText: /Ask Fern to check the workshop notebook/ });
  assert.equal(await ownExample.count(), 1);
  assert.doesNotMatch(await ownExample.innerText(), /memory:recall|Earlier reminder for the model/);
  await page.unroute(brackenHistory);
  // On a phone the card stays inside the screen.
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(origin + "/bots/bracken");
  await page.getByRole("heading", { name: "Bracken", level: 1, exact: true }).waitFor();
  await job.getByRole("status").getByText("Ready to read", { exact: true }).waitFor();
  const jobBox = await job.boundingBox();
  assert.ok(jobBox && jobBox.x >= 0 && jobBox.x + jobBox.width <= 390, "live job card overflowed the phone viewport");
  await assertHobAccessibility(page);

  // The example chip goes once the example has been sent, so run it again from the workshop's own text.
  assert.equal(await button("Try an example").count(), 0, "the example was offered again after it ran");
  await message.fill(await page.evaluate(() => fetch("/v1/hearth").then(response => response.json()).then(snapshot => snapshot.chatExample)));
  await button("Send").click();
  await page.getByRole("article", { name: "Live job", exact: true }).nth(1).getByRole("status").getByText("Ready to read", { exact: true }).waitFor();

  // Exercise the live cancellation contract against a task whose worker
  // already started; a stop request in that state leaves an uncertain outcome.
  const stopWork = { id: "stop-step", recipient: "fern", sender: "bot:bracken", kind: "task", status: "waiting", priority: 0, attempts: 1,
    subject: "Verify the draft", origin_turn_id: "stop-turn", task_id: "stop-task", created_at: new Date().toISOString() };
  const activeTask = { id: "stop-task", actor: "bot:fern", state: "TASK_APPROVAL_STATE_RUNNING", revision: "8" };
  await page.route(url => url.pathname === "/v1/hearth", async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), demo: false } });
  });
  await page.route("**/v1/activity?**", route => route.fulfill({ json: { items: [stopWork] } }));
  await page.route("**/v1/task-approvals?**", route => route.fulfill({ json: { records: [activeTask] } }));
  await page.route("**/v1/inbox/fern/stop-step", route => route.fulfill({ json: stopWork }));
  await page.route("**/v1/task-approvals/stop-task", route => route.fulfill({ json: { record: { ...activeTask, revision: "9" } } }));
  await page.route("**/v1/task-approvals/stop-task/cancel", route => route.fulfill({ json: { record: { ...activeTask, revision: "10", state: "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN" } } }));
  await page.reload();
  const stoppedJob = job.filter({ hasText: "Verify the draft" });
  await stoppedJob.getByText("Job details", { exact: true }).click();
  await stoppedJob.getByText("Verify the draft", { exact: true }).first().waitFor();
  const cancellation = page.waitForRequest(r => r.method() === "POST" && r.url().endsWith("/stop-task/cancel"));
  await stoppedJob.getByRole("button", { name: "Stop step: Verify the draft", exact: true }).click();
  assert.equal((await cancellation).postDataJSON().revision, "9");
  await stoppedJob.getByRole("status").getByText("Outcome uncertain", { exact: true }).waitFor();
  await stoppedJob.getByRole("button", { name: "Review uncertain outcome · Fern" }).waitFor();
});
