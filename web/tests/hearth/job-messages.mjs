// Writing from one job's page: drafts, files and refused messages.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertTapArea, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post, snapshot }) => {
  const open = async (options = {}) => {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    return { context, page: await context.newPage() };
  };
  const main = page => page.getByRole("main");
  const h1 = page => page.getByRole("heading", { level: 1 });
  const talk = page => main(page).locator(".hb-job-talk");
  const box = page => main(page).getByRole("textbox", { name: "Message Hazel about this job", exact: true });
  const add = async (request, title, outcome) => (await post("/v1/hearth/jobs", { request, title, outcome, bot: "hazel", team: "hollow", context: "", formats: [] })).id;
  const reaches = (id, state) => expect.poll(async () => (await snapshot()).jobs.find(j => j.id === id).state, { timeout: 30_000 }).toBe(state);
  const long = await add("job-page-long", "Compare every energy tariff we were offered this winter and say which one is cheapest", "# Tariffs\nCompare them [sample approval]");
  await reaches(long, "waiting");
  const plain = await add("job-page-plain", "Boiler service", "Find someone to service the boiler");
  await reaches(plain, "delivered");
  // In-app moves only, as a reload forgets what was typed.
  const toOther = (page, title) => main(page).getByRole("link", { name: new RegExp(`^${title}`) }).click();

  // The workshop as it might report it.
  const shaped = (page, change) => page.route("**/v1/hearth", async route => {
    const response = await route.fetch(), data = await response.json();
    change(data.jobs.find(j => j.id === plain));
    await route.fulfill({ response, json: data });
  });

  await step("unsent words survive Back and Forward, and stay with their job", async () => {
    const { context, page } = await open();
    await page.goto(`${origin}/jobs/${plain}`);
    await box(page).fill("Ask them about Friday");
    await toOther(page, "Compare every energy");
    await expect(box(page)).toHaveValue("");
    await page.goBack();
    await expect(box(page)).toHaveValue("Ask them about Friday");
    await page.goForward();
    await page.goBack();
    await expect(box(page)).toHaveValue("Ask them about Friday");
    await context.close();
  });

  await step("attached files stay with their job", async () => {
    const { context, page } = await open();
    // The sample workshop takes no uploads.
    await page.route("**/v1/uploads", route => route.fulfill({ json: route.request().method() === "GET"
      ? { enabled: true, max_bytes: 100000, max_files: 4, media_types: ["text/plain"] }
      : { upload_id: "quote", expires_at: new Date(Date.now() + 3600_000).toISOString(), filename: "quote.txt" } }));
    await page.goto(`${origin}/jobs/${plain}`);
    await expect(main(page).getByRole("button", { name: "Attach files" })).toBeEnabled();
    await main(page).getByLabel("Choose attachments").setInputFiles({ name: "quote.txt", mimeType: "text/plain", buffer: Buffer.from("90 pounds") });
    await main(page).getByText("quote.txt", { exact: true }).waitFor();
    await toOther(page, "Compare every energy");
    await expect(h1(page).first()).toHaveText(/^Compare every/);
    await expect(main(page).getByText("quote.txt", { exact: true })).toHaveCount(0);
    await page.goBack();
    await main(page).getByText("quote.txt", { exact: true }).waitFor();
    await context.close();
  });

  await step("a refused message is kept and says why", async () => {
    const { context, page } = await open();
    await page.route("**/v1/chat-turns", route => route.request().method() === "POST"
      ? route.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ error: "That message was refused." }) }) : route.continue());
    await page.goto(`${origin}/jobs/${plain}`);
    await box(page).fill("Is Friday free?");
    await talk(page).getByRole("button", { name: "Send", exact: true }).click();
    await talk(page).getByRole("alert").filter({ hasText: "Not sent. That message was refused." }).waitFor();
    await expect(box(page)).toHaveValue("Is Friday free?");
    await assertHobAccessibility(page);
    await context.close();
  });

  await step("sending from a job leaves the main chat's draft", async () => {
    const { context, page } = await open();
    await page.goto(`${origin}/jobs/${plain}`);
    await main(page).getByRole("link", { name: "Chat with Hazel", exact: true }).click();
    const chat = page.getByRole("textbox", { name: "Message", exact: true });
    await chat.fill("Half a thought");
    await page.goBack();
    await box(page).fill("Which day suits?");
    await talk(page).getByRole("button", { name: "Send", exact: true }).click();
    await talk(page).locator(".msg:not(.me)").filter({ hasText: "scripted preview" }).waitFor({ timeout: 30_000 });
    await expect(box(page)).toHaveValue("");
    await main(page).getByRole("link", { name: "Chat with Hazel", exact: true }).click();
    await expect(chat).toHaveValue("Half a thought");
    await context.close();
  });

  await step("a waiting request can be reached from the record on a phone", async () => {
    const { context, page } = await open({ viewport: { width: 390, height: 844 }, hasTouch: true });
    await page.goto(`${origin}/jobs/${long}`);
    const review = main(page).getByRole("button", { name: "Review request", exact: true });
    await assertTapArea("Review request", review);
    await review.click();
    await expect(talk(page).getByRole("button", { name: /^Approve/ })).toBeFocused();
    await expect(talk(page).getByRole("button", { name: /^Approve/ })).toBeInViewport();
    await context.close();
  });

  await step("a long title leaves the request's top and the message box on screen", async () => {
    const { context, page } = await open();
    await page.goto(`${origin}/jobs/${long}`);
    await talk(page).locator(".hb-request").waitFor();
    await expect.poll(() => page.evaluate(() => {
      const at = selector => document.querySelector(selector).getBoundingClientRect();
      return at(".hb-job-talk .composer").bottom <= innerHeight && at(".hb-job-talk .hb-request").top >= at(".hb-job-talk .thread").top - 1;
    })).toBe(true);
    await expect(h1(page)).toHaveCount(1);
    await context.close();
  });

  await step("a link in the messages looks like one", async () => {
    const { context, page } = await open();
    await shaped(page, job => { job.replies = [{ id: "elsewhere", turn: "elsewhere", at: new Date().toISOString() }]; });
    await page.goto(`${origin}/jobs/${plain}`);
    const link = talk(page).getByRole("link", { name: "your chat with Hazel", exact: true });
    await expect(link).toHaveCSS("text-decoration-line", "underline");
    await assertHobAccessibility(page);
    await context.close();
  });

  await step("a change of account keeps no unsent words", async () => {
    const { context, page } = await open();
    let user;
    await page.route("**/v1/session", async route => {
      if (!user) return route.continue();
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), user_id: user } });
    });
    await page.goto(`${origin}/jobs/${plain}`);
    await box(page).fill("Mine alone");
    user = "someone-else";
    await page.evaluate(() => dispatchEvent(new Event("online")));
    await page.waitForURL(`${origin}/`);
    await page.goto(`${origin}/jobs/${plain}`);
    await expect(box(page)).toHaveValue("");
    await context.close();
  });
});

async function step(name, check) {
  try { await check(); }
  catch (error) { throw new Error(`${name}: ${error.message}`, { cause: error }); }
}
