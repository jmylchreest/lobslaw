// Requests for approval: a hob's thread, the drawer and late answers.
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
  const home = approvalsPage.getByRole("main"), waiting = home.getByRole("article");
  const review = home.getByRole("button", { name: "Review", exact: true });
  await expect(review).toHaveAccessibleDescription("Pip needs your approval");
  assert.equal(await home.getByRole("button", { name: "Approve once", exact: true }).count(), 0);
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
  await expect(waiting).toHaveCount(0);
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
    const card = name => home.getByRole("article", { name: `${name} needs your approval`, exact: true });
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
    else await expect(approvalsPage.locator("#hearth-main"), `an answer ${late} dropped focus`).toBeFocused();
  }
  rereadFails = false;
  held = Promise.resolve();
  otherTasks.length = 0;
  // The drawer fits a phone, and answering keeps focus.
  await approvalsPage.setViewportSize({ width: 390, height: 844 });
  pipTask = drawerTask;
  await approvalsPage.reload();
  await openDrawer();
  const phoneDrawer = await drawer.boundingBox();
  assert.ok(phoneDrawer.x >= 0 && phoneDrawer.x + phoneDrawer.width <= 390, `the drawer runs off a phone: ${JSON.stringify(phoneDrawer)}`);
  await drawer.getByRole("button", { name: "Approve once", exact: true }).click();
  await drawer.waitFor({ state: "detached" });
  await expect(waiting).toHaveCount(0);
  await expect(approvalsPage.locator("#hearth-main"), "answering on a phone dropped focus").toBeFocused();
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
});
