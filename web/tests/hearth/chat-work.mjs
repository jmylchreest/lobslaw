// Work started in chat, while the lead's own turn still runs.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  const workContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const workPage = await workContext.newPage();
  const stops = [];
  let exampleTurn;
  workPage.on("request", request => {
    const path = new URL(request.url()).pathname;
    if (request.method() === "DELETE" && path.startsWith("/v1/chat-turns")) stops.push(path);
    if (request.method() === "POST" && path === "/v1/chat-turns") exampleTurn ??= request.postDataJSON().id;
  });
  // Answers say the example is still running, so the lead stays busy.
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
  // Reached through All jobs, without reloading the chat.
  await workPage.getByRole("group", { name: "Job threads", exact: true }).getByRole("link", { name: "All jobs", exact: true }).click();
  await workPage.getByRole("heading", { name: "Jobs", level: 1, exact: true }).waitFor();
  const workRow = workPage.getByRole("main").getByRole("region", { name: /^Running/ }).locator(`a[href$="/${exampleTurn}"]`);
  await workRow.waitFor({ timeout: 30_000 });
  // Work started in chat has no number of its own.
  await expect(workRow).not.toContainText("HOB-");
  await workRow.click();
  await workPage.waitForURL(`${origin}/threads/${exampleTurn}`);
  const workMain = workPage.getByRole("main");
  await workMain.getByRole("textbox", { name: "Message Bracken about this job", exact: true }).waitFor();
  await expect(workMain.locator(".hb-job-facts")).toContainText("From the main chat");
  await expect(workMain.locator(".hb-job-facts")).not.toContainText("HOB-");
  // The shared-out steps are listed, and counted under the title.
  await workMain.getByRole("heading", { name: "Steps", exact: true }).waitFor();
  assert.ok(await workMain.locator(".hb-job-board-record li").count() > 0, "no steps");
  await expect(workMain.locator(".hb-page-intro")).toHaveText(/^\d of \d steps? done\./);
  await expect(workMain.locator(".composer-hint")).toHaveText("Bracken is busy. You can reply when it finishes.");
  await expect(workMain.locator(".hb-thread-busy"), "nothing on screen says who is busy").toBeVisible();
  await expect(workMain.getByRole("button", { name: "Send", exact: true })).toBeDisabled();
  await expect(workMain.getByRole("button", { name: "Stop response", exact: true })).toHaveCount(0);
  await assertHobAccessibility(workPage);
  // A phone says so too, in place of where the message goes.
  await workPage.setViewportSize({ width: 390, height: 844 });
  await expect(workMain.locator(".hb-thread-busy")).toBeVisible();
  await expect(workMain.locator(".hb-thread-route")).toBeHidden();
  await expect(workMain.getByRole("button", { name: "Stop response", exact: true })).toHaveCount(0);
  await workPage.setViewportSize({ width: 1440, height: 950 });
  // Hobs: a hob busy with one of these steps opens this page.
  await workPage.getByRole("navigation", { name: "Sections", exact: true }).getByRole("link", { name: "Hobs", exact: true }).click();
  await workPage.getByRole("heading", { name: "Three hobs live here", level: 1, exact: true }).waitFor();
  const handedCards = workPage.locator('.hb-hob-card[data-status="Working"]').filter({ has: workPage.getByRole("heading", { name: /^(Hazel|Quill)$/ }) });
  await expect.poll(() => handedCards.getByRole("link", { name: "Open job thread", exact: true }).evaluateAll(links => links.map(link => link.getAttribute("href"))), { message: "no working hob's card opened the chat work's page", timeout: 15_000 })
    .toContain(`/threads/${exampleTurn}`);
  await expect(handedCards.getByRole("link", { name: /^Watch (Hazel|Quill) work$/ })).toHaveCount(0);
  assert.deepEqual(stops, [], "the chat work's page stopped the lead's turn");
  released = true;
  await workContext.unrouteAll({ behavior: "ignoreErrors" });
  await workContext.close();
});
