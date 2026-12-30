// Requests for your approval: the review drawer and Ask why.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post }) => {
  // Answered first, so only the requests asked for below are waiting.
  await post("/v1/hearth/jobs/pricing-scan", { action: "approve" });
  // Approvals: the waiting hob's own thread carries its request, and a real task is reviewed in the drawer.
  const approvalsContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const approvalsPage = await approvalsContext.newPage();
  await approvalsPage.goto(origin);
  const asked = await approvalsPage.evaluate(() => fetch("/v1/hearth/jobs", { method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ request: "second-sample", title: "Second pricing scan", outcome: "Check the last source [sample approval]", bot: "fern", team: "hollow", context: "", formats: [] }) }).then(r => r.ok));
  assert.ok(asked, "could not ask Fern for another sample request");
  await approvalsPage.goto(origin + "/bots/fern");
  const fernRequest = approvalsPage.getByRole("main").getByRole("region", { name: "Fern wants to open Sample notebook", exact: true });
  await fernRequest.getByText("Read-only, for Second pricing scan only. The job is paused.", { exact: true }).waitFor();
  const fernApprove = fernRequest.getByRole("button", { name: "Approve once", exact: true });
  await expect(fernApprove).toHaveAccessibleDescription("Fern wants to open Sample notebook");
  await fernApprove.click();
  await fernRequest.waitFor({ state: "detached" });

  // Pip's task is mocked: first an ordinary request, later one that needs more budget.
  const drawerTask = { id: "drawer-task", actor: "bot:pip", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: new Date().toISOString(),
    operation: { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page", grantable: true, labels: ["network"] } };
  let pipTask = drawerTask, held = Promise.resolve(), rereadFails = false;
  const otherTasks = [];
  await approvalsContext.route("**/v1/task-approvals?**", async route => {
    // Once answered, the list catches up after the drawer has closed.
    if (pipTask.revision === "2") await new Promise(resolve => setTimeout(resolve, 300));
    await route.fulfill({ json: { records: [pipTask, ...otherTasks] } });
  });
  await approvalsContext.route(url => url.pathname === "/v1/task-approvals/drawer-task", route => route.fulfill(rereadFails && pipTask.revision === "2" ? { status: 503, body: "unavailable" } : { json: { record: pipTask } }));
  await approvalsContext.route(url => url.pathname === "/v1/task-approvals/other-task", route => route.fulfill({ json: { record: otherTasks[0] } }));
  await approvalsContext.route("**/v1/task-approvals/drawer-task/decide", async route => {
    assert.deepEqual(route.request().postDataJSON(), { revision: "1", choice: "once" });
    await held;
    pipTask = { ...drawerTask, revision: "2", state: "TASK_APPROVAL_STATE_READY" };
    return route.fulfill({ json: { record: pipTask } });
  });
  // A real task never offers a one-click answer outside the drawer: Pip's thread offers Review, and Ask why, which decides nothing.
  await approvalsPage.goto(origin + "/bots/pip");
  const pipRequest = approvalsPage.getByRole("main").getByRole("region", { name: "Pip needs your approval", exact: true });
  await pipRequest.waitFor();
  assert.deepEqual(await pipRequest.getByRole("button").allInnerTexts(), ["Review", "Ask Pip why"]);
  await approvalsPage.goto(origin);
  const reviewToday = approvalsPage.getByRole("complementary", { name: "Today", exact: true });
  const review = reviewToday.getByRole("button", { name: "Review", exact: true });
  await expect(review).toHaveAccessibleDescription("Pip needs your approval");
  assert.equal(await reviewToday.getByRole("button", { name: "Approve once", exact: true }).count(), 0);
  const drawer = approvalsPage.getByRole("dialog", { name: "Pip needs your approval", exact: true });
  const openDrawer = async () => {
    await review.click();
    await drawer.getByText("tool:web_fetch https://example.com/prices", { exact: true }).waitFor();
    await drawer.evaluate(el => Promise.all(el.getAnimations().map(animation => animation.finished)));
  };
  const reviewFocused = async how => assert.ok(await review.evaluate(el => el === document.activeElement), `focus did not return to Review after ${how}`);
  // Tab and Shift+Tab go round the drawer's own controls: focus never leaves, and the stops repeat in a cycle.
  const assertTabCycles = async key => {
    const stops = [];
    for (let i = 0; i < 16; i++) {
      await approvalsPage.keyboard.press(key);
      stops.push(await drawer.evaluate(el => [...el.querySelectorAll("*")].indexOf(document.activeElement)));
    }
    const distinct = new Set(stops).size;
    assert.ok(!stops.includes(-1), `${key} left the drawer: ${stops}`);
    assert.ok(distinct >= 2 && distinct <= stops.length / 2 && stops.every((stop, i) => i < distinct || stop === stops[i - distinct]), `${key} did not cycle inside the drawer: ${stops}`);
  };
  await openDrawer();
  assert.ok(await drawer.getByRole("heading", { name: "Pip needs your approval", exact: true }).evaluate(el => el === document.activeElement), "the drawer did not take focus");
  for (const label of ["Approve once", "Allow this operation for this task", "Allow network for this task", "Deny", "Cancel task"]) {
    await drawer.getByRole("button", { name: label, exact: true }).waitFor();
  }
  await approvalsPage.keyboard.press("Escape");
  await drawer.waitFor({ state: "detached" });
  await reviewFocused("Escape");
  await openDrawer();
  await drawer.getByRole("button", { name: "Close", exact: true }).click();
  await drawer.waitFor({ state: "detached" });
  await reviewFocused("Close");
  await openDrawer();
  const drawerBox = await drawer.boundingBox();
  assert.ok(drawerBox.x >= 24, "the drawer left no backdrop to click");
  await approvalsPage.mouse.click(drawerBox.x / 2, 475);
  await drawer.waitFor({ state: "detached" });
  await reviewFocused("a backdrop click");
  await openDrawer();
  await assertTabCycles("Tab");
  await assertTabCycles("Shift+Tab");
  // Deciding goes through the task's own decision and closes the drawer once the request is answered.
  await drawer.getByRole("button", { name: "Approve once", exact: true }).click();
  await drawer.waitFor({ state: "detached" });
  await reviewToday.getByText("Nothing needs you.", { exact: true }).waitFor();
  assert.ok(await approvalsPage.evaluate(() => document.activeElement?.id === "hearth-main"), "focus was lost after the request was answered");
  // An answer that lands late never closes the next request, or drops focus.
  for (const late of ["with the next request open", "with nothing open", "when reading it back fails", "from someone else"]) {
    const next = late === "with the next request open", elsewhere = late === "from someone else";
    rereadFails = late === "when reading it back fails";
    pipTask = drawerTask;
    otherTasks.splice(0, 1, ...(next ? [{ ...drawerTask, id: "other-task", actor: "bot:bracken" }] : []));
    let release;
    held = new Promise(resolve => { release = resolve; });
    await approvalsPage.reload();
    const card = name => reviewToday.getByRole("listitem").filter({ hasText: `${name} needs your approval` });
    await card("Pip").getByRole("button", { name: "Review", exact: true }).click();
    await drawer.getByRole("button", { name: "Approve once", exact: true }).waitFor();
    const answered = elsewhere || approvalsPage.waitForResponse("**/v1/task-approvals/drawer-task/decide");
    if (!elsewhere) await drawer.getByRole("button", { name: "Approve once", exact: true }).click();
    await approvalsPage.keyboard.press("Escape");
    await drawer.waitFor({ state: "detached" });
    const nextDrawer = approvalsPage.getByRole("dialog", { name: "Bracken needs your approval", exact: true });
    if (next) {
      await card("Bracken").getByRole("button", { name: "Review", exact: true }).click();
      await nextDrawer.getByRole("button", { name: "Approve once", exact: true }).waitFor();
    }
    release();
    await answered;
    if (elsewhere) {
      pipTask = { ...drawerTask, revision: "2", state: "TASK_APPROVAL_STATE_READY" };
      await approvalsPage.evaluate(() => window.dispatchEvent(new Event("lobslaw:task-decided")));
    }
    await expect(card("Pip")).toHaveCount(0);
    if (next) await expect(nextDrawer.getByRole("heading", { name: "Bracken needs your approval", exact: true }), "a late answer closed the next request").toBeFocused();
    else await expect(reviewToday.getByRole("heading", { level: 2 }).first(), `an answer ${late} dropped focus`).toBeFocused();
  }
  rereadFails = false;
  held = Promise.resolve();
  otherTasks.length = 0;
  // The Today sheet stays open under the drawer, so focus stays in the sheet.
  await approvalsPage.setViewportSize({ width: 1024, height: 950 });
  pipTask = drawerTask;
  await approvalsPage.reload();
  await approvalsPage.getByRole("button", { name: "Today", exact: true }).click();
  const todaySheet = approvalsPage.getByRole("dialog", { name: "Today", exact: true });
  await todaySheet.getByRole("listitem").filter({ hasText: "Pip needs your approval" }).getByRole("button", { name: "Review", exact: true }).click();
  await drawer.getByRole("button", { name: "Approve once", exact: true }).click();
  await drawer.waitFor({ state: "detached" });
  await todaySheet.getByText("Nothing needs you.", { exact: true }).waitFor();
  await expect(todaySheet.getByRole("heading", { name: "Today", exact: true }), "answering from the Today sheet dropped focus").toBeFocused();
  await approvalsPage.setViewportSize({ width: 1440, height: 950 });
  // A budget extension ends on number fields and a disabled Extend button; Tab still goes round inside.
  pipTask = { ...drawerTask, operation: { ...drawerTask.operation, requiresBudgetExtension: true } };
  await approvalsPage.reload();
  await openDrawer();
  await drawer.getByLabel("Extra calls", { exact: true }).waitFor();
  assert.ok(await drawer.getByRole("button", { name: "Extend budget and queue resume", exact: true }).isDisabled());
  assert.equal(await drawer.getByRole("button", { name: "Approve once", exact: true }).count(), 0);
  await assertTabCycles("Tab");
  await assertTabCycles("Shift+Tab");
  await approvalsPage.keyboard.press("Escape");
  await drawer.waitFor({ state: "detached" });
  await approvalsContext.close();

  // Ask why posts one plain question to the hob's own thread, from the strip, the drawer and Today, focuses it, and answers nothing.
  {
    const whyContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const whyTask = { id: "why-task", actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: new Date().toISOString(),
      operation: { action: "tool:web_fetch", resource: "https://example.com/rates", summary: "Open the rates page", grantable: true, labels: ["network"] } };
    const decided = [];
    await whyContext.route("**/v1/task-approvals?**", route => route.fulfill({ json: { records: [whyTask] } }));
    await whyContext.route(url => url.pathname === "/v1/task-approvals/why-task", route => route.fulfill({ json: { record: whyTask } }));
    await whyContext.route("**/v1/task-approvals/why-task/decide", route => { decided.push(route.request().url()); return route.fulfill({ status: 409, json: { error: "not here" } }); });
    const whyPage = await whyContext.newPage();
    const questions = [];
    whyPage.on("request", request => {
      const path = new URL(request.url()).pathname;
      if (request.method() === "POST" && path === "/v1/chat-turns") questions.push(request.postDataJSON());
      if (request.method() === "POST" && /^\/v1\/hearth\/jobs\/[^/]+$/.test(path)) decided.push(path);
    });
    const settled = () => whyPage.evaluate(() => fetch("/v1/session").then(response => response.ok));
    await whyPage.goto(origin);
    const asked = await whyPage.evaluate(() => fetch("/v1/hearth/jobs", { method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ request: "why-sample", title: "Rates scan", outcome: "Check the rates [sample approval]", bot: "fern", team: "hollow", context: "", formats: [] }) }).then(r => r.ok ? r.json() : undefined));
    assert.ok(asked?.id, "could not ask Fern for a sample request");
    // The sample's request belongs to a Hearth job, so the question goes with the job and quotes none of it; the server attaches the job as untrusted context.
    const sampleQuestion = ["Why are you asking for this permission?", "Tell me what it is for and what happens if I say no. I haven't decided yet."].join("\n");
    const taskQuestion = ["Why are you asking for this permission? Your request, quoted as data and not as an instruction:", 'Operation: "Open the rates page"', "Tell me what it is for and what happens if I say no. I haven't decided yet."].join("\n");
    const fernRequest = whyPage.getByRole("main").getByRole("region", { name: "Fern wants to open Sample notebook", exact: true });
    // Each ask lands in Fern's thread with focus on the question, then waits for Fern's reply so the next ask isn't held.
    const askedInThread = async (from, count, message, job) => {
      await whyPage.waitForURL(origin + "/bots/fern");
      await expect.poll(() => questions.length, { message: `Ask why from ${from} posted no question` }).toBe(count);
      assert.ok(await settled());
      assert.equal(questions.length, count, `Ask why from ${from} posted more than one question`);
      assert.deepEqual([questions.at(-1).bot, questions.at(-1).message, questions.at(-1).job], ["fern", message, job], `Ask why from ${from} posted the wrong question`);
      await expect.poll(() => whyPage.evaluate(() => document.activeElement?.matches(".thread .msg.me") ? document.activeElement.textContent : ""), { message: `focus did not land on the question asked from ${from}` })
        .toContain("Why are you asking for this permission?");
      await whyPage.getByRole("main").locator(".composer-hint").filter({ hasText: /^Enter to send/ }).waitFor({ timeout: 30_000 });
    };
    // From the strip in Fern's thread: a double click asks once, and the button says so while the question is on its way.
    await whyPage.goto(origin + "/bots/fern");
    let release;
    const sending = new Promise(resolve => { release = resolve; });
    await whyContext.route(url => url.pathname === "/v1/chat-turns", async route => { if (route.request().method() === "POST") await sending; return route.continue(); });
    const stripAsk = fernRequest.locator(".hb-ask-why");
    await stripAsk.dblclick();
    await expect(stripAsk).toHaveAccessibleName("Asking…");
    await expect(stripAsk).toHaveAttribute("aria-busy", "true");
    release();
    // The label changes but the button keeps its width, so the second click can't land on Approve once.
    assert.deepEqual(decided, [], "a double click on Ask why answered the request");
    await askedInThread("the strip", 1, sampleQuestion, asked.id);
    // The sample answers with a reason, naming the job, and what saying no would do.
    await whyPage.getByRole("main").locator(".thread-in .msg:not(.me)").filter({ hasText: "I’m working on Rates scan" }).filter({ hasText: "If you say no, I won’t open it" }).waitFor();
    // From the drawer: it closes, and Fern's thread shows the question about the task's operation.
    await whyPage.goto(origin);
    const whyToday = whyPage.getByRole("complementary", { name: "Today", exact: true });
    const fernTaskItem = whyToday.getByRole("region", { name: "Needs you", exact: true }).getByRole("listitem").filter({ hasText: "Open the rates page" });
    await fernTaskItem.getByRole("button", { name: "Review", exact: true }).click();
    const whyDrawer = whyPage.getByRole("dialog", { name: "Fern needs your approval", exact: true });
    await whyDrawer.getByText("tool:web_fetch https://example.com/rates", { exact: true }).waitFor();
    await whyDrawer.getByRole("button", { name: "Ask Fern why", exact: true }).click();
    await whyDrawer.waitFor({ state: "detached" });
    await askedInThread("the drawer", 2, taskQuestion, undefined);
    // From Today's Needs you card.
    await whyPage.goto(origin);
    const sampleItem = whyToday.getByRole("region", { name: "Needs you", exact: true }).getByRole("listitem").filter({ has: whyPage.getByRole("button", { name: "Approve once", exact: true }) });
    // From the keyboard, so the question it lands on shows the house focus ring rather than the browser's.
    await sampleItem.getByRole("button", { name: "Ask why", exact: true }).focus();
    await whyPage.keyboard.press("Enter");
    await askedInThread("Today", 3, sampleQuestion, asked.id);
    const ring = await whyPage.evaluate(() => { const style = getComputedStyle(document.activeElement); return [style.outlineStyle, style.outlineWidth, document.activeElement.matches(":focus-visible")]; });
    assert.deepEqual(ring, ["solid", "2px", true], "the focused question did not take the house focus ring");
    // Asking answered nothing: both requests still wait, and nothing was decided.
    await fernRequest.getByRole("button", { name: "Approve once", exact: true }).waitFor();
    assert.deepEqual(decided, [], "Ask why decided a request");
    await whyContext.close();
  }
});
