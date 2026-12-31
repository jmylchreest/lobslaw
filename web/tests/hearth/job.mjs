// One job's page: either address, every state, a slow reply, refused actions and a missing job.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertTapArea, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post, snapshot }) => {
  const asked = await post("/v1/hearth/jobs", { request: "job-page-wait", title: "Tariff scan", outcome: "Compare the tariffs [sample approval]", bot: "fern", team: "hollow", context: "", formats: [] });
  await expect.poll(async () => (await snapshot()).jobs.find(j => j.id === asked.id).state, { timeout: 30_000 }).toBe("waiting");

  const open = async (options = {}) => {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    const page = await context.newPage(), posts = [];
    page.on("request", request => {
      const path = new URL(request.url()).pathname;
      if (request.method() === "POST" && /^\/v1\/(hearth\/jobs\/[^/]+|task-approvals\/[^/]+\/decide)$/.test(path)) posts.push(path);
    });
    return { context, page, posts };
  };
  const h1 = page => page.getByRole("heading", { level: 1 });
  const main = page => page.getByRole("main");
  const box = (page, hob) => main(page).getByRole("textbox", { name: `Message ${hob} about this job`, exact: true });
  const fits = async (page, label) => assert.equal(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), 0, `${label} scrolls sideways`);

  // Both addresses, every width, light and dark.
  for (const [width, height] of [[1440, 900], [1024, 768], [390, 844]]) for (const colorScheme of ["light", "dark"]) {
    const { context, page } = await open({ viewport: { width, height }, colorScheme, hasTouch: width < 500 });
    for (const path of [`/jobs/${asked.id}`, `/threads/${asked.id}`]) {
      await page.goto(origin + path);
      await expect(h1(page)).toHaveText("Tariff scan");
      await expect(h1(page)).toHaveCount(1);
      await main(page).getByText("Waiting for you.", { exact: true }).waitFor();
      await box(page, "Fern").waitFor();
      await main(page).getByRole("heading", { name: "What Fern has done", exact: true }).waitFor();
      await main(page).getByRole("heading", { name: "You asked", exact: true }).waitFor();
      await expect(page).toHaveTitle(/Tariff scan/);
      await fits(page, `${path} at ${width}`);
    }
    await assertHobAccessibility(page);
    if (width < 500) {
      for (const name of ["Message Fern about this job", "Stop this job"]) await assertTapArea(name, main(page).getByRole("button", { name, exact: true }));
      // The reply box comes last on a phone, one tap from the request.
      const [record, talk] = await Promise.all([main(page).locator(".hb-job-board-record").boundingBox(), main(page).locator(".hb-job-board-talk").boundingBox()]);
      assert.ok(record.y < talk.y, "the reply box is not last on a phone");
    }
    await main(page).getByRole("button", { name: "Message Fern about this job", exact: true }).click();
    await expect(box(page, "Fern")).toBeFocused();
    await expect(box(page, "Fern")).toBeInViewport();
    await context.close();
  }

  // Every state, as the workshop would report it.
  {
    const { context, page, posts } = await open();
    let now = {};
    await context.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch(), body = await response.json();
      for (const job of body.jobs) if (job.id === asked.id) Object.assign(job, now);
      body.demo = false;
      await route.fulfill({ response, json: body });
    });
    const states = [
      ["queued", "Queued. Fern hasn’t started yet.", ["Stop this job"]],
      ["admitted", "Queued. Fern hasn’t started yet.", ["Stop this job"]],
      ["working", "Fern is working on it.", ["Stop this job"]],
      ["waiting", "Waiting for you.", ["Stop this job"]],
      ["uncertain", "Fern needs you to check a step.", []],
      ["delivered", /^Fern finished this/, []],
      ["failed", "Fern couldn’t finish this.", ["Start again"]],
      ["cancelled", "Stopped.", ["Start again"]],
      ["denied", "Stopped. Permission was denied.", ["Start again"]],
    ];
    for (const [state, words, actions] of states) {
      now = { state, task: state === "waiting" || state === "uncertain" ? "real-task" : "", error: state === "failed" ? "The site did not answer." : "" };
      await page.goto(`${origin}/threads/${asked.id}`);
      await expect(main(page).locator(".hb-page-intro")).toHaveText(words);
      for (const name of ["Stop this job", "Start again"]) await expect(main(page).getByRole("button", { name, exact: true }), `${state}: ${name}`).toHaveCount(actions.includes(name) ? 1 : 0);
      await expect(main(page).getByRole("heading", { name: "Teach it once" })).toHaveCount(state === "delivered" ? 1 : 0);
      if (state === "failed") await main(page).getByRole("alert").filter({ hasText: "The site did not answer." }).waitFor();
      if (state === "waiting") {
        // A real request is reviewed, never answered in one click.
        await main(page).getByRole("button", { name: "Review", exact: true }).waitFor();
        await main(page).getByRole("button", { name: "Ask Fern why", exact: true }).waitFor();
        await expect(main(page).getByRole("button", { name: /Approve|Deny|Allow/ })).toHaveCount(0);
        await main(page).getByRole("link", { name: "Open task evidence", exact: true }).waitFor();
      }
      if (state === "uncertain") await expect(main(page).getByRole("link", { name: "Inspect task recovery", exact: true })).toHaveAttribute("href", "/approvals/real-task");
      await assertHobAccessibility(page);
    }
    assert.deepEqual(posts, [], "looking at a job changed it");

    // A refused stop or start again leaves the job as it was and says why.
    await context.route(url => url.pathname === `/v1/hearth/jobs/${asked.id}`, route => route.fulfill({ status: 409, json: { error: "The job has moved on." } }));
    page.on("dialog", dialog => void dialog.accept());
    for (const [state, name] of [["working", "Stop this job"], ["failed", "Start again"]]) {
      now = { state, task: "", error: "" };
      await page.goto(`${origin}/jobs/${asked.id}`);
      const button = main(page).getByRole("button", { name, exact: true });
      await button.click();
      await page.getByRole("status").filter({ hasText: "The job has moved on." }).waitFor();
      await expect(button).toBeFocused();
      await expect(button).not.toHaveAttribute("aria-disabled", "true");
      await expect(page.getByText("Started again as a new job.")).toHaveCount(0);
    }
    await context.close();
  }

  // A slow reply is still there, once, after leaving and coming back.
  {
    const { context, page } = await open();
    let release;
    const held = new Promise(resolve => { release = resolve; });
    await context.route("**/v1/chat-turns/*", async route => { await held; await route.continue(); });
    await page.goto(`${origin}/jobs/${asked.id}`);
    await box(page, "Fern").fill("Which tariffs are in scope?");
    await main(page).getByRole("button", { name: "Send", exact: true }).click();
    await expect(box(page, "Fern")).toHaveValue("");
    await page.getByRole("navigation", { name: "Sections", exact: true }).getByRole("link", { name: "Jobs", exact: true }).click();
    await main(page).getByRole("heading", { name: "Jobs", level: 1 }).waitFor();
    release();
    await main(page).locator(`a[href="/threads/${asked.id}"]`).click();
    await expect(h1(page)).toHaveText("Tariff scan");
    const talk = main(page).locator(".hb-job-talk");
    await talk.locator(".msg:not(.me)").filter({ hasText: "scripted preview" }).waitFor({ timeout: 30_000 });
    await expect(talk.locator(".msg.me").filter({ hasText: "Which tariffs are in scope?" })).toHaveCount(1);
    await expect(talk.locator(".msg:not(.me)").filter({ hasText: "scripted preview" })).toHaveCount(1);
    await context.close();
  }

  // Stopping for real says so and keeps the keyboard's place.
  {
    const { context, page } = await open();
    page.on("dialog", dialog => void dialog.accept());
    await page.goto(`${origin}/jobs/${asked.id}`);
    await main(page).getByRole("button", { name: "Stop this job", exact: true }).click();
    await expect(main(page).locator(".hb-page-intro")).toHaveText("Stopped.");
    await expect(main(page).getByRole("heading", { name: "You asked", exact: true })).toBeFocused();
    await main(page).getByRole("button", { name: "Start again", exact: true }).click();
    await page.getByRole("status").filter({ hasText: "Started again as a new job." }).waitFor();
    await expect.poll(async () => (await snapshot()).jobs.filter(j => j.origin === `retry:${asked.id}`).length).toBe(1);
    const again = (await snapshot()).jobs.find(j => j.origin === `retry:${asked.id}`);
    await page.goto(`${origin}/jobs/${again.id}`);
    await expect(main(page).getByRole("link", { name: /^Started again from HOB-/ })).toHaveAttribute("href", `/jobs/${asked.id}`);
    await context.close();
  }

  // A missing job says so with a way back; other pages' links still arrive.
  {
    const { context, page } = await open();
    for (const path of ["/jobs/no-such-job", "/threads/no-such-job"]) {
      await page.goto(origin + path);
      await expect(h1(page)).toHaveText("Job not found");
      await assertHobAccessibility(page);
      await main(page).getByRole("link", { name: "All jobs", exact: true }).click();
      await expect(h1(page)).toHaveText("Jobs");
    }
    await page.goto(origin + "/artifacts/support-report");
    await main(page).getByRole("link", { name: /View work record/ }).click();
    await expect(h1(page)).toHaveText("What people keep asking us");
    await main(page).getByRole("link", { name: /^Read What people keep asking us/ }).click();
    await page.waitForURL(/\/artifacts\/support-report\?version=1$/);
    await context.close();
  }

  // Work the lead shared out shows its steps.
  {
    const { context, page } = await open();
    let turn;
    page.on("request", request => { if (request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns") turn = request.postDataJSON().id; });
    await page.goto(origin);
    await main(page).getByRole("heading", { level: 1 }).waitFor();
    await page.goto(origin + "/bots/bracken");
    await page.getByRole("textbox", { name: "Message", exact: true }).fill((await snapshot()).chatExample);
    await main(page).getByRole("button", { name: "Send", exact: true }).click();
    await expect.poll(() => turn).toBeTruthy();
    const row = page.getByRole("group", { name: "Job threads", exact: true }).locator(`a[href="/threads/${turn}"]`);
    await row.click({ timeout: 30_000 });
    await main(page).getByRole("heading", { name: "Steps", exact: true }).waitFor();
    await box(page, "Bracken").waitFor();
    assert.ok(await main(page).locator(".hb-job-board-record li").count() > 0, "no steps");
    await main(page).getByText(/\d of \d steps? done\./).waitFor();
    await assertHobAccessibility(page);
    await context.close();
  }

  await keepsWhatWasTyped({ browser, origin, post, snapshot, open });
});

// Drafts, waiting requests, stopping and starting again.
async function keepsWhatWasTyped({ origin, post, snapshot, open }) {
  const main = page => page.getByRole("main");
  const h1 = page => page.getByRole("heading", { level: 1 });
  const talk = page => main(page).locator(".hb-job-talk");
  const box = page => main(page).getByRole("textbox", { name: "Message Fern about this job", exact: true });
  const add = async (request, title, outcome) => (await post("/v1/hearth/jobs", { request, title, outcome, bot: "fern", team: "hollow", context: "", formats: [] })).id;
  const reaches = (id, state) => expect.poll(async () => (await snapshot()).jobs.find(j => j.id === id).state, { timeout: 30_000 }).toBe(state);
  const long = await add("job-page-long", "Compare every energy tariff we were offered this winter and say which one is cheapest", "# Tariffs\nCompare them [sample approval]");
  await reaches(long, "waiting");
  const plain = await add("job-page-plain", "Boiler service", "Find someone to service the boiler");
  await reaches(plain, "delivered");
  // In-app moves only, as a reload forgets what was typed.
  const toOther = (page, title) => main(page).getByRole("link", { name: new RegExp(`^${title}`) }).click();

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
    await main(page).getByRole("link", { name: "Chat with Fern", exact: true }).click();
    const chat = page.getByRole("textbox", { name: "Message", exact: true });
    await chat.fill("Half a thought");
    await page.goBack();
    await box(page).fill("Which day suits?");
    await talk(page).getByRole("button", { name: "Send", exact: true }).click();
    await talk(page).locator(".msg:not(.me)").filter({ hasText: "scripted preview" }).waitFor({ timeout: 30_000 });
    await expect(box(page)).toHaveValue("");
    await main(page).getByRole("link", { name: "Chat with Fern", exact: true }).click();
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

  // The workshop as it might report it.
  const shaped = (page, change) => page.route("**/v1/hearth", async route => {
    const response = await route.fetch(), data = await response.json();
    change(data.jobs.find(j => j.id === plain));
    await route.fulfill({ response, json: data });
  });

  await step("a link in the messages looks like one", async () => {
    const { context, page } = await open();
    await shaped(page, job => { job.replies = [{ id: "elsewhere", turn: "elsewhere", at: new Date().toISOString() }]; });
    await page.goto(`${origin}/jobs/${plain}`);
    const link = talk(page).getByRole("link", { name: "your chat with Fern", exact: true });
    await expect(link).toHaveCSS("text-decoration-line", "underline");
    await assertHobAccessibility(page);
    await context.close();
  });

  await step("an accepted stop says so and isn't offered again", async () => {
    const { context, page } = await open();
    page.on("dialog", dialog => void dialog.accept());
    await shaped(page, job => { job.state = "working"; });
    await page.route(`**/v1/hearth/jobs/${plain}`, route => route.fulfill({ json: {} }));
    await page.goto(`${origin}/jobs/${plain}`);
    await main(page).getByRole("button", { name: "Stop this job", exact: true }).click();
    await expect(main(page).locator(".hb-page-intro")).toHaveText("Asked to stop.");
    await expect(main(page).getByRole("button", { name: "Stop this job" })).toHaveCount(0);
    await context.close();
  });

  await step("a lost reply to Start again doesn't start it twice", async () => {
    const stopped = await add("job-page-lost", "Gutter quote", "Get a quote [sample approval]");
    await reaches(stopped, "waiting");
    await post(`/v1/hearth/jobs/${stopped}`, { action: "cancel" });
    const { context, page } = await open();
    await page.route(`**/v1/hearth/jobs/${stopped}`, async route => { await route.fetch(); await route.abort(); });
    await page.goto(`${origin}/jobs/${stopped}`);
    await main(page).getByRole("button", { name: "Start again", exact: true }).click();
    const next = main(page).getByRole("link", { name: /^Open HOB-/ });
    await expect(next).toBeFocused();
    await expect(main(page).getByRole("button", { name: "Start again" })).toHaveCount(0);
    assert.equal((await snapshot()).jobs.filter(j => j.origin === `retry:${stopped}`).length, 1);
    await next.click();
    await expect(main(page).getByRole("link", { name: /^Started again from HOB-/ })).toBeVisible();
    await context.close();
  });

  await step("shared-out work isn't called missing before activity is read", async () => {
    const { context, page } = await open();
    await page.route("**/v1/activity*", () => {});
    await page.goto(`${origin}/threads/not-read-yet`);
    await expect(h1(page)).toHaveText("Opening the job…");
    await page.unrouteAll({ behavior: "ignoreErrors" });
    await context.close();
  });
}

async function step(name, check) {
  try { await check(); }
  catch (error) { throw new Error(`${name}: ${error.message}`, { cause: error }); }
}
