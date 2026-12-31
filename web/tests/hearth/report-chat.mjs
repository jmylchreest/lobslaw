// Chat about a report: the panel follows the page's hob, keeps the reader's place and attaches the right version.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post, snapshot }) => {
  // The panel follows the page's hob, and closing, widening or switching keeps the reader's place.
  {
    const besideContext = await browser.newContext({ viewport: { width: 1280, height: 700 }, serviceWorkers: "block" });
    const besidePage = await besideContext.newPage();
    const text = Array.from({ length: 40 }, (_, i) => `Paragraph ${i + 1} of the brief.${[20, 22].includes(i) ? "\n\nDone." : ""}`).join("\n\n"), date = new Date().toISOString();
    const brief = { id: "long-brief", title: "Long brief", bot: "bracken", team: "hollow", approved: 0, versions: [{ number: 1, base: 0, text, date, job: "", files: [] }] };
    const entry = { id: "long-brief-1", kind: "result", title: "Long brief", text: "", artifact: "long-brief", version: 1, bot: "bracken", team: "hollow", date, read: true, archived: false };
    await besideContext.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch(), body = await response.json();
      await route.fulfill({ response, json: { ...body, artifacts: [...body.artifacts, brief], deliveries: [...body.deliveries, entry] } });
    });
    // An earlier job sits above the brief, and can be made to load late.
    const early = new Date(Date.now() - 3600_000).toISOString();
    const earlier = { id: "earlier-job", recipient: "bracken", sender: "operator", kind: "task", status: "done", priority: 0, attempts: 1, subject: "An earlier job", result: "One.\n\nTwo.\n\nThree.", created_at: early, completed_at: early };
    let loads = Promise.resolve();
    await besideContext.route(url => url.pathname === "/v1/bots/bracken/inbox", async route => {
      const response = await route.fetch(), body = await response.json();
      await loads;
      await route.fulfill({ response, json: { ...body, items: [...body.items ?? [], earlier] } });
    });
    let extra = 0;
    await besideContext.route(url => url.pathname === "/v1/bots", async route => {
      const response = await route.fetch(), body = await response.json();
      const more = bots => [...bots, ...Array.from({ length: extra }, (_, i) => ({ ...bots.find(bot => bot.id === "fern"), id: `extra-${i}`, display_name: `Extra ${i}` }))];
      await route.fulfill({ response, json: Array.isArray(body) ? more(body) : { ...body, bots: more(body.bots) } });
    });
    const panel = besidePage.getByRole("complementary", { name: "Chat", exact: true });
    const main = besidePage.getByRole("main"), hobName = panel.getByRole("heading", { level: 2 }).first();
    const inPanel = name => panel.getByRole("button", { name, exact: true });
    const place = (root, words) => root.getByText(words, { exact: true }).evaluate(el => Math.round(el.getBoundingClientRect().top));
    const near = (words, before, why) => expect.poll(async () => Math.abs(await place(main, words) - before) <= 3, why).toBe(true);

    // A hob picked on Files gives way to a report's own hob, even when that is the lead.
    await besidePage.goto(origin + "/artifacts");
    await inPanel("Chat with Fern").click();
    await expect(hobName).toHaveText("Fern");
    await main.getByRole("link", { name: /Long brief/ }).click();
    await expect(hobName).toHaveText("Bracken");

    // Closing leaves the report where it was.
    await main.getByText("Paragraph 30 of the brief.", { exact: true }).scrollIntoViewIfNeeded();
    const reading = await place(main, "Paragraph 30 of the brief.");
    await inPanel("Close chat").click();
    await expect(besidePage.getByRole("button", { name: "Chat with Bracken", exact: true })).toBeFocused();
    await near("Paragraph 30 of the brief.", reading, "closing the chat moved the report");
    await besidePage.keyboard.press("Control+j");

    // The chat comes back where it was read to.
    const line = "Paragraph 12 of the brief.";
    await panel.getByText(line, { exact: true }).waitFor();
    await panel.getByText("An earlier job").first().waitFor();
    await panel.getByLabel("Conversation", { exact: true }).evaluate((pane, words) => {
      const row = [...pane.querySelectorAll("p")].find(el => el.textContent === words);
      pane.scrollTop += row.getBoundingClientRect().top - pane.getBoundingClientRect().top - 40;
    }, line);
    // Measured from the panel, as the page behind it can scroll.
    const lineTop = async () => await place(panel, line) - Math.round((await panel.boundingBox()).y);
    const read = await lineTop();
    const kept = why => expect.poll(async () => Math.abs(await lineTop() - read) <= 3, why).toBe(true);
    // The scroll is noted on the next frame.
    await besidePage.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))));
    await inPanel("Close chat").click();
    await besidePage.keyboard.press("Control+j");
    await kept("reopening the chat lost its place");
    await inPanel("Chat with Pip").click();
    await inPanel("Chat with Bracken").click();
    await kept("switching hob and back lost the chat's place");
    let loaded;
    loads = new Promise(resolve => { loaded = resolve; });
    await inPanel("Chat with Pip").click();
    await inPanel("Chat with Bracken").click();
    await panel.getByText(line, { exact: true }).waitFor();
    await expect(panel.getByText("An earlier job")).toHaveCount(0);
    await kept("the chat lost its place while an earlier job loaded");
    loaded();
    await panel.getByText("An earlier job").first().waitFor();
    await kept("an earlier job moved the chat when it loaded");

    // Of two lines that say the same, it returns to the one being read.
    const done = panel.getByText("Done.", { exact: true }).first();
    const doneTop = async () => await done.evaluate(el => Math.round(el.getBoundingClientRect().top - el.closest('[aria-label="Conversation"]').getBoundingClientRect().top));
    await done.evaluate(el => {
      const pane = el.closest('[aria-label="Conversation"]');
      pane.scrollTop += el.getBoundingClientRect().top - pane.getBoundingClientRect().top - 4;
    });
    const resting = await doneTop();
    const stays = why => expect.poll(async () => Math.abs(await doneTop() - resting) <= 3, why).toBe(true);
    await besidePage.waitForTimeout(100);
    loads = new Promise(resolve => { loaded = resolve; });
    await inPanel("Chat with Pip").click();
    await inPanel("Chat with Bracken").click();
    await done.waitFor();
    await expect(panel.getByText("An earlier job")).toHaveCount(0);
    await stays("the chat went to another line that says the same");
    loaded();
    await panel.getByText("An earlier job").first().waitFor();
    await stays("the repeated line moved when an earlier job loaded");
    await done.evaluate((el, words) => {
      const pane = el.closest('[aria-label="Conversation"]'), row = [...pane.querySelectorAll("p")].find(p => p.textContent === words);
      pane.scrollTop += row.getBoundingClientRect().top - pane.getBoundingClientRect().top - 40;
    }, line);
    await kept("the test could not go back to its line");
    await besidePage.waitForTimeout(100);
    await inPanel("Widen chat").click();
    await besidePage.getByRole("button", { name: "Put chat back beside the page", exact: true }).click();
    await kept("widening and back lost the chat's place");
    await near("Paragraph 30 of the brief.", reading, "putting the chat back moved the report");

    // A report removed on the full page stays removed.
    await main.getByRole("button", { name: "Ask Bracken", exact: true }).click();
    await panel.getByText("Asking about", { exact: true }).waitFor();
    await inPanel("Widen chat").click();
    await besidePage.getByRole("button", { name: "Remove report context", exact: true }).click();
    await expect(besidePage.getByText("Asking about", { exact: true })).toHaveCount(0);
    await besidePage.goBack();
    await besidePage.waitForURL(url => url.pathname === "/artifacts/long-brief");
    await expect(hobName).toHaveText("Bracken");
    await expect(panel.getByText("Asking about", { exact: true })).toHaveCount(0);

    // Asking one hob why, then opening another's chat, leaves focus there.
    await panel.getByRole("textbox", { name: "Message", exact: true }).fill("Hello from the report");
    await inPanel("Send").click();
    await panel.locator(".msg.me").filter({ hasText: "Hello from the report" }).waitFor();
    await inPanel("Send").waitFor({ timeout: 30000 });
    await inPanel("Chat with Fern").click();
    let release;
    const held = new Promise(resolve => { release = resolve; });
    await besideContext.route(url => url.pathname === "/v1/chat-turns", async route => {
      if (route.request().method() === "POST") await held;
      await route.fallback();
    });
    await inPanel("Ask Fern why").first().click();
    await inPanel("Chat with Bracken").click();
    await besidePage.waitForTimeout(500);
    await expect(hobName, "a question for one hob took focus in another's chat").toBeFocused();
    release();
    await besidePage.waitForTimeout(500);
    await expect(hobName).toBeFocused();

    // Each hob's draft keeps its own report, wherever it is sent from.
    let posted;
    await besideContext.route(url => url.pathname === "/v1/chat-turns", async route => {
      if (route.request().method() !== "POST") return route.fallback();
      posted = route.request().postDataJSON();
      await route.fulfill({ status: 503, json: { error: "Not now." } });
    });
    const about = (root, title) => root.locator(".hb-chat-report").getByRole("link", { name: title, exact: true });
    const sends = async (root, id, version, why) => {
      posted = undefined;
      await root.getByRole("textbox", { name: "Message", exact: true }).fill("Is this finished?");
      await root.getByRole("button", { name: "Send", exact: true }).click();
      await expect.poll(() => posted?.report, why).toEqual({ id, version });
    };
    await main.getByRole("button", { name: "Ask Bracken", exact: true }).click();
    await panel.getByRole("textbox", { name: "Message", exact: true }).fill("Is this finished?");
    await besidePage.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: "Files", exact: true }).click();
    await main.getByRole("link", { name: /What people keep asking us/ }).first().click();
    await main.getByRole("button", { name: "Ask Pip", exact: true }).click();
    const pipVersion = Number(await main.getByLabel("Version", { exact: true }).inputValue());
    await about(panel, "What people keep asking us").waitFor();
    await inPanel("Chat with Bracken").click();
    await about(panel, "Long brief").waitFor();
    await expect(panel.getByRole("textbox", { name: "Message", exact: true })).toHaveValue("Is this finished?");
    await sends(panel, "long-brief", 1, "asking another hob changed the first one's report");
    await besidePage.setViewportSize({ width: 1024, height: 700 });
    await besidePage.getByRole("link", { name: "Chat with Bracken", exact: true }).click();
    await besidePage.waitForURL(url => url.pathname === "/" && url.searchParams.get("report") === "long-brief" && url.searchParams.get("version") === "1");
    await about(main, "Long brief").waitFor();
    await sends(main, "long-brief", 1, "the Chat link lost the report");
    await besidePage.getByRole("navigation", { name: "Conversations" }).getByRole("link", { name: /Pip/ }).click();
    await about(main, "What people keep asking us").waitFor();
    await sends(main, "support-report", pipVersion, "opening a hob from the list lost its report");

    // An old link to a version that is gone leaves the draft's report alone.
    const follow = to => besidePage.evaluate(to => {
      history.pushState({ key: `link-${to}` }, "", to);
      dispatchEvent(new PopStateEvent("popstate", { state: history.state }));
    }, to);
    for (const gone of ["report=long-brief&version=99", "report=support-report&version=1", "report=nowhere&version=1", "report=long-brief"]) {
      await follow(`/bots/bracken?${gone}`);
      await expect(main.getByRole("textbox", { name: "Message", exact: true })).toHaveValue("Is this finished?");
      await expect(about(main, "Long brief"), `${gone} replaced the draft's report`).toBeVisible();
    }
    await besidePage.setViewportSize({ width: 1280, height: 700 });
    await besidePage.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: "Files", exact: true }).click();
    if (await inPanel("Chat with Bracken").count()) await inPanel("Chat with Bracken").click();
    await sends(panel, "long-brief", 1, "a link to a missing version took the report off the draft");

    // A link can arrive before its version does. The draft takes it once it is there.
    const refreshed = () => besidePage.waitForResponse(response => new URL(response.url()).pathname === "/v1/hearth");
    await follow("/bots/bracken?report=long-brief&version=2");
    await refreshed();
    await expect(main.locator(".hb-chat-report")).toContainText("Long brief · v1");
    brief.versions.push({ ...brief.versions[0], number: 2, base: 1 });
    await expect(main.locator(".hb-chat-report"), "a version that arrived after its link was ignored").toContainText("Long brief · v2");
    await sends(main, "long-brief", 2, "the draft kept the older version");
    await main.getByRole("button", { name: "Remove report context", exact: true }).click();
    await refreshed();
    await expect(main.locator(".hb-chat-report"), "a removed report came back").toHaveCount(0);

    // Removing the report also drops a link still waiting for its version.
    await follow("/bots/bracken?report=long-brief&version=1");
    await expect(main.locator(".hb-chat-report")).toContainText("Long brief · v1");
    await follow("/bots/bracken?report=long-brief&version=3");
    await main.getByRole("button", { name: "Remove report context", exact: true }).click();
    brief.versions.push({ ...brief.versions[0], number: 3, base: 2 });
    await refreshed();
    await refreshed();
    await expect(main.locator(".hb-chat-report"), "a removed report came back when its link's version arrived").toHaveCount(0);
    await besidePage.goto(origin + "/artifacts/long-brief");

    // Any number of hobs leaves room for the message box.
    extra = 40;
    await besidePage.setViewportSize({ width: 1280, height: 600 });
    await besidePage.reload();
    await inPanel("Chat with Extra 39").waitFor({ state: "attached" });
    const card = await panel.boundingBox(), send = await inPanel("Send").boundingBox();
    assert.ok(send.y + send.height <= card.y + card.height, "many hobs pushed Send out of the panel");
    const name = await hobName.boundingBox(), close = await inPanel("Close chat").boundingBox();
    assert.ok(close.x > name.x + name.width && close.y < card.y + 80, "many hobs pushed Close onto its own row");
    await besideContext.close();
  }
  // A question about a report, asked beside it and then in the full chat.
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const link = (name) => page.getByRole("link", { name, exact: true });
  const message = page.getByRole("textbox", {name:"Message"});
  await post("/v1/hearth/jobs/pricing-scan", { action: "approve" });
  await expect.poll(async () => (await snapshot()).jobs.find(job => job.id === "pricing-scan").state, { timeout: 30_000 }).toBe("delivered");
  await page.goto(origin+"/jobs/pricing-scan");
  await link("Read delivery →").click();
  const delivery = page.getByRole("region", { name: "Delivery" });
  await delivery.getByRole("heading", { name: "Findings" }).waitFor();
  await delivery.getByRole("link", { name: "Report details" }).click();
  await page.getByRole("heading", { name: "Findings" }).waitFor();
  // Beside the report first, then widened to the full chat.
  await button("Ask Fern").click();
  const reportChat = page.getByRole("complementary", { name: "Chat", exact: true });
  await reportChat.getByText("Asking about", { exact: true }).waitFor();
  await expect(reportChat.getByRole("textbox", { name: "Message" })).toBeFocused();
  await reportChat.getByRole("button", { name: "Widen chat", exact: true }).click();
  await page.getByRole("button", { name: "Put chat back beside the page", exact: true }).waitFor();
  assert.match(page.url(), /\/bots\/fern\?report=pricing-scan&version=1$/);
  assert.equal(await message.inputValue(), "");
  await message.fill("What were the findings?");
  const reportRequest = page.waitForRequest(r => r.method() === "POST" && r.url().endsWith("/v1/chat-turns"));
  await button("Send").click();
  assert.deepEqual((await reportRequest).postDataJSON().report, { id: "pricing-scan", version: 1 });
  await page.getByText("From Competitor pricing scan (v1):", {exact:true}).waitFor();
  await button("Remove report context").click();
  assert.equal(new URL(page.url()).searchParams.has("report"),false);
});
