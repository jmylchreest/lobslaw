// Ask why: one question to the hob, which answers no request.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post }) => {
  // Answered first, so only the request asked for below is waiting.
  await post("/v1/hearth/jobs/pricing-scan", { action: "approve" });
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
  // Each ask posts one question, and focus lands on it in Fern's thread.
  const askedInThread = async (from, count, message, job, path = "/bots/fern") => {
    await whyPage.waitForURL(origin + path);
    await expect.poll(() => questions.length, { message: `Ask why from ${from} posted no question` }).toBe(count);
    assert.ok(await settled());
    assert.equal(questions.length, count, `Ask why from ${from} posted more than one question`);
    assert.deepEqual([questions.at(-1).bot, questions.at(-1).message, questions.at(-1).job], ["fern", message, job], `Ask why from ${from} posted the wrong question`);
    await expect.poll(() => whyPage.evaluate(() => document.activeElement?.matches(".thread .msg.me") ? document.activeElement.textContent : ""), { message: `focus did not land on the question asked from ${from}` })
      .toContain("Why are you asking for this permission?");
  };
  // Fern takes one question at a time, so wait for this reply.
  const replied = (thread = whyPage.getByRole("main")) => thread.locator(".composer-hint").filter({ hasText: /^Enter to send/ }).waitFor({ timeout: 30_000 });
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
  await replied();
  // The sample answers with a reason, naming the job, and what saying no would do.
  await whyPage.getByRole("main").locator(".thread-in .msg:not(.me)").filter({ hasText: "I’m working on Rates scan" }).filter({ hasText: "If you say no, I won’t open it" }).waitFor();
  // From the request's page: the question about its operation joins the chat beside it, and the page stays.
  await whyPage.goto(origin);
  const fernTaskItem = whyPage.getByRole("main").getByRole("article", { name: "Fern needs your approval", exact: true }).filter({ hasText: "Open the rates page" });
  await fernTaskItem.getByRole("link", { name: "Review", exact: true }).click();
  const whyReview = whyPage.getByRole("main"), whyPanel = whyPage.getByRole("complementary", { name: "Chat", exact: true });
  await whyReview.locator("pre").getByText("tool:web_fetch  https://example.com/rates").waitFor();
  await whyReview.getByRole("button", { name: "Ask Fern why", exact: true }).click();
  await askedInThread("the request's page", 2, taskQuestion, undefined, "/approvals/why-task");
  await whyPanel.locator(".thread .msg.me").filter({ hasText: 'Operation: "Open the rates page"' }).waitFor();
  await replied(whyPanel);
  await expect(whyReview.getByRole("button", { name: "Allow once", exact: true }), "asking took the choices away").toBeVisible();
  assert.equal(new URL(whyPage.url()).pathname, "/approvals/why-task", "asking left the request's page");
  // From the sample's card on Home.
  await whyPage.goto(origin);
  const sampleItem = whyPage.getByRole("main").getByRole("article", { name: "Fern wants to open Sample notebook", exact: true });
  // From the keyboard, so the question it lands on shows the house focus ring rather than the browser's.
  await sampleItem.getByRole("button", { name: "Ask why", exact: true }).focus();
  await whyPage.keyboard.press("Enter");
  await askedInThread("Home", 3, sampleQuestion, asked.id);
  const ring = await whyPage.evaluate(() => { const style = getComputedStyle(document.activeElement); return [style.outlineStyle, style.outlineWidth, document.activeElement.matches(":focus-visible")]; });
  assert.deepEqual(ring, ["solid", "2px", true], "the focused question did not take the house focus ring");
  // Asking answered nothing: both requests still wait, and nothing was decided.
  await fernRequest.getByRole("button", { name: "Approve once", exact: true }).waitFor();
  assert.deepEqual(decided, [], "Ask why decided a request");
  await whyContext.close();
});
