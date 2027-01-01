// Slow and lost answers, from a job's page and in chat.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post, snapshot }) => {
  const open = async () => {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC" });
    return { context, page: await context.newPage() };
  };
  const main = page => page.getByRole("main");
  const talk = page => main(page).locator(".hb-job-talk");
  const box = page => main(page).getByRole("textbox", { name: "Message Hazel about this job", exact: true });
  const { id } = await post("/v1/hearth/jobs", { request: "job-page-once", title: "Window quote", outcome: "Get a quote", bot: "hazel", team: "hollow", context: "", formats: [] });
  await expect.poll(async () => (await snapshot()).jobs.find(j => j.id === id).state, { timeout: 30_000 }).toBe("delivered");

  // The server takes the message, but nothing about it gets back.
  const losing = async page => {
    const lost = { on: true, ids: [] };
    await page.route(url => url.pathname.startsWith("/v1/chat-turns"), async route => {
      const request = route.request(), posting = request.method() === "POST";
      if (posting) lost.ids.push(request.postDataJSON().id);
      if (!lost.on) return route.continue();
      if (posting) await route.fetch();
      return route.abort();
    });
    return lost;
  };
  const unsure = page => page.getByRole("alert").filter({ hasText: "Couldn't confirm this was sent." });

  const once = step("a message whose answer is lost goes once, and clears when it shows", async () => {
    const { context, page } = await open();
    const lost = await losing(page);
    await page.goto(`${origin}/jobs/${id}`);
    await box(page).fill("Only say this once");
    const send = talk(page).getByRole("button", { name: "Send", exact: true });
    await send.click();
    await unsure(page).waitFor();
    await expect(page.getByText("Not sent")).toHaveCount(0);
    await expect(box(page)).toHaveValue("Only say this once");
    await send.click();
    await expect.poll(() => lost.ids.length).toBe(4);
    await unsure(page).waitFor();
    assert.equal(new Set(lost.ids).size, 1, "Send again used a new ID");
    lost.on = false;
    await expect(box(page)).toHaveValue("", { timeout: 15_000 });
    await expect(unsure(page)).toHaveCount(0);
    await expect(talk(page).locator(".msg.me").filter({ hasText: "Only say this once" })).toHaveCount(1);
    assert.equal((await snapshot()).jobs.find(j => j.id === id).replies.length, 1);
    // Hazel takes one message at a time, so let this reply finish.
    await talk(page).locator(".msg:not(.me)").filter({ hasText: "scripted preview" }).waitFor({ timeout: 30_000 });
    await context.close();
  });

  const inChat = step("the main chat follows the same rule, and keeps newer words", async () => {
    const { context, page } = await open();
    const lost = await losing(page);
    await page.goto(`${origin}/bots/quill`);
    const chat = page.getByRole("textbox", { name: "Message", exact: true });
    await chat.fill("One for the chat");
    await main(page).getByRole("button", { name: "Send", exact: true }).click();
    await unsure(page).waitFor();
    await chat.fill("Something newer");
    lost.on = false;
    await expect(unsure(page)).toHaveCount(0, { timeout: 15_000 });
    await expect(chat).toHaveValue("Something newer");
    await expect(main(page).getByText("One for the chat", { exact: true })).toHaveCount(1);
    await context.close();
  });

  // Two hobs, so neither waits for the other.
  await Promise.all([once, inChat]);

  await step("a slow reply is still there, once, after leaving and coming back", async () => {
    const { context, page } = await open();
    let release;
    const held = new Promise(resolve => { release = resolve; });
    await context.route("**/v1/chat-turns/*", async route => { await held; await route.continue(); });
    await page.goto(`${origin}/jobs/${id}`);
    await box(page).fill("Which windows are in scope?");
    await main(page).getByRole("button", { name: "Send", exact: true }).click();
    await expect(box(page)).toHaveValue("");
    await page.getByRole("navigation", { name: "Sections", exact: true }).getByRole("link", { name: "Jobs", exact: true }).click();
    await main(page).getByRole("heading", { name: "Jobs", level: 1 }).waitFor();
    release();
    await main(page).locator(`a[href="/threads/${id}"]`).click();
    await main(page).getByRole("heading", { name: "Window quote", level: 1, exact: true }).waitFor();
    // One answer to this and one to the message before it.
    await expect(talk(page).locator(".msg:not(.me)").filter({ hasText: "scripted preview" })).toHaveCount(2, { timeout: 30_000 });
    await expect(talk(page).locator(".msg.me").filter({ hasText: "Which windows are in scope?" })).toHaveCount(1);
    await context.close();
  });
});

async function step(name, check) {
  try { await check(); }
  catch (error) { throw new Error(`${name}: ${error.message}`, { cause: error }); }
}
