import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { gate, operation, request, requestDesk } from "./helpers/requests.mjs";
import { workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  const desk = requestDesk(browser), { rule, put, move, ids } = desk;
  const refusal = { status: 409, json: { error: "task revision changed" } };
  const single = url => url.pathname === "/v1/task-approvals/a";
  const away = route => route.fulfill({ status: 503, body: "unavailable" });
  const heading = (main, name) => main.getByRole("heading", { level: 1, name, exact: true });
  // One request, open and ready to answer.
  const ready = async (open, ...others) => {
    const opened = await open();
    put(request("a"), ...others);
    await opened.page.goto(`${origin}/approvals/a`);
    await opened.allow.waitFor();
    await opened.settle(opened.allow);
    return opened;
  };

  await rule("a refusal that changed nothing says why, and keeps the buttons", async open => {
    const { main, allow, said } = await ready(open);
    desk.answer = ({ route }) => route.fulfill({ status: 500, json: { error: "the store is busy" } });
    await allow.click();
    await expect(said).toHaveText("The server couldn’t confirm your answer. the store is busy. It is unchanged and still waiting.");
    await expect(allow).toBeVisible();
    await main.getByRole("button", { name: "Check again", exact: true }).click();
    await main.getByText("Checked just now. It is unchanged.").waitFor();
    assert.deepEqual(ids(), ["a"], "checking again answered it");
  });

  await rule("a refusal because it changed shows the new one, which can be answered", async open => {
    const { main, allow, said, settle } = await ready(open);
    desk.answer = ({ route }) => {
      move("a", "WAITING", "2", { operation: { ...operation, resource: "https://example.com/other" } });
      return route.fulfill(refusal);
    };
    await allow.click();
    await expect(said).toHaveText("Your answer wasn’t taken. task revision changed. It has changed since. Check it again.");
    await expect(main.locator("pre").first()).toContainText("https://example.com/other");
    desk.answer = undefined;
    await settle(allow);
    await allow.click();
    await expect(said).toHaveText("Allowed once.");
    assert.equal(desk.posted.at(-1).revision, "2");
  });

  await rule("a lost reply says so, and how the request stands", async open => {
    const { allow, said } = await ready(open);
    desk.answer = ({ route }) => { move("a", "READY"); return route.abort(); };
    await allow.click();
    await expect(said).toHaveText("Your answer was sent, but no reply came back. It has been answered and shows as Queued.");
  });

  await rule("changed by someone else, then answered by them", async open => {
    const { main, allow, said, read, settle } = await ready(open);
    move("a", "WAITING", "2", { operation: { ...operation, resource: "https://example.com/swapped" } });
    await read();
    await expect(said).toHaveText("This request changed while it was open. Check it again before deciding.");
    await settle(allow);
    move("a", "DENIED", "3");
    await read();
    await heading(main, "Quill’s request").waitFor();
    await expect(said).toHaveText("This changed while it was open. It has been answered and shows as Denied.");
    await expect(allow).toHaveCount(0);
    await expect(main.getByRole("heading", { level: 2, name: "Quill", exact: true }), "focus was lost with the buttons").toBeFocused();
    assert.deepEqual(desk.posted, []);
  });

  await rule("answered by someone else while open", async open => {
    const { said, read } = await ready(open);
    move("a", "DENIED");
    await read();
    await expect(said).toHaveText("This changed while it was open. It has been answered and shows as Denied.");
  });

  await rule("out of time while open, with no new revision", async open => {
    const { allow, said, read } = await ready(open);
    move("a", "EXPIRED", "1");
    await read();
    await expect(said).toHaveText("This changed while it was open. It has expired. Nothing more can be decided.");
    await expect(allow).toHaveCount(0);
  });

  await rule("a stop with no reply says how the job stands, not that it was answered", async open => {
    const { page, main, said } = await open();
    put(request("a", { state: "RUNNING" }));
    desk.answer = ({ route }) => route.abort();
    await page.goto(`${origin}/approvals/a`);
    await main.getByRole("button", { name: "Stop the whole job", exact: true }).click();
    await expect(said).toHaveText("Your answer was sent, but no reply came back. It shows as Running.");
  });

  await rule("gone while open, and gone before", async open => {
    const { page, main, read } = await ready(open);
    desk.records = [];
    await read();
    await heading(main, "That request has gone").waitFor();
    await expect(main.getByRole("button")).toHaveCount(0);
    await page.goto(`${origin}/approvals/never-was`);
    await heading(main, "That request has gone").waitFor();
  });

  await rule("a late answer stays with its own request", async open => {
    const { page, main, allow, said, settle } = await ready(open, request("other", { actor: "bot:hazel", operation: { ...operation, summary: "Open the rates page" } }));
    const { held, release } = gate();
    desk.answer = async ({ accept }) => { await held; await accept(); };
    await allow.click();
    await expect(said).toHaveText("Sending…");
    await main.getByRole("link", { name: "All requests" }).click();
    await main.getByRole("link", { name: /^Review: Open the rates page/ }).click();
    await heading(main, "Hazel needs your approval").waitFor();
    const answered = page.waitForResponse("**/v1/task-approvals/a/decide");
    release();
    await answered;
    await settle(allow);
    await expect(said, "a late answer landed on another request").toHaveText("");
    assert.deepEqual(ids(), ["a"]);
  });

  await rule("left while sending: still sending on return, and a refusal is said elsewhere", async open => {
    const { page, main, allow, said } = await ready(open);
    const { held, release } = gate();
    desk.answer = async ({ route }) => { await held; await route.fulfill(refusal); };
    await allow.click();
    await main.getByRole("link", { name: "All requests" }).click();
    await main.getByRole("link", { name: /^Review:/ }).click();
    await expect(said).toHaveText("Sending…");
    await page.clock.runFor(1200);
    await expect(allow, "choices came back while still sending").toHaveAttribute("aria-disabled", "true");
    await main.getByRole("link", { name: "All requests" }).click();
    release();
    await main.getByRole("alert").filter({ hasText: "Open the pricing page" }).filter({ hasText: "wasn’t taken" }).waitFor();
  });

  await rule("a failed read keeps the list that was read", async open => {
    const { context, page, main } = await open();
    put(request("a"));
    await page.goto(`${origin}/approvals`);
    const row = main.getByRole("link", { name: /^Review:/ });
    await row.waitFor();
    await context.route(url => url.pathname === "/v1/task-approvals", away);
    await main.getByRole("button", { name: "Refresh" }).click();
    await main.getByText("Couldn’t read all requests just now.").waitFor();
    await expect(row).toHaveCount(1);
  });

  await rule("a failed first read says only that", async open => {
    const { context, page, main } = await open();
    await context.route(single, away);
    await page.goto(`${origin}/approvals/a`);
    await main.getByRole("heading", { name: "Couldn’t load this request" }).waitFor();
    assert.equal(await main.getByText("Nothing has been decided.").count(), 0);
  });

  // Every time limit is held until a check says it has passed.
  const limits = async context => {
    await context.addInitScript(() => {
      const held = [];
      AbortSignal.timeout = () => { const limit = new AbortController(); held.push(limit); return limit.signal; };
      window.outOfTime = () => held.splice(0).forEach(limit => limit.abort(new DOMException("too long", "TimeoutError")));
    });
    return page => page.evaluate(() => window.outOfTime());
  };
  /** Never answers a read of the request, and counts them. */
  const hang = async context => {
    const reads = [];
    await context.route(single, route => { reads.push(route); });
    return reads;
  };
  /** Runs the clock until a read is held. One still going skips its turn. */
  const nextHeld = (page, reads) => expect.poll(async () => { await page.clock.runFor(5000); return reads.length; }).toBe(1);

  await rule("a first read that hangs is asked once, then given up", async open => {
    const { context, page, main, allow } = await open();
    const expire = await limits(context), reads = await hang(context);
    put(request("a"));
    await page.goto(`${origin}/approvals/a`);
    await main.getByRole("heading", { name: "Opening the request" }).waitFor();
    await expect.poll(() => reads.length).toBe(1);
    await page.clock.runFor(20_000);
    assert.equal(reads.length, 1, "reads piled up");
    await expire(page);
    await main.getByRole("heading", { name: "Couldn’t load this request" }).waitFor();
    await context.unroute(single);
    await main.getByRole("button", { name: "Try again", exact: true }).click();
    await allow.waitFor();
  });

  await rule("a later read that hangs is given up, and an answer never waits for it", async open => {
    const { context, page, main, allow, said, settle } = await open();
    const expire = await limits(context);
    put(request("a"));
    await page.goto(`${origin}/approvals/a`);
    await allow.waitFor();
    const reads = await hang(context);
    await nextHeld(page, reads);
    await page.clock.runFor(20_000);
    assert.equal(reads.length, 1, "reads piled up");
    await expire(page);
    await main.getByText("Couldn’t check for changes just now.").waitFor();
    await page.clock.runFor(5000);
    await expect.poll(() => reads.length).toBe(2);
    await context.unroute(single);
    await settle(allow);
    desk.answer = ({ route }) => route.fulfill({ status: 500, json: { error: "the store is busy" } });
    await allow.click();
    await expect(said).toHaveText("The server couldn’t confirm your answer. the store is busy. It is unchanged and still waiting.");
  });

  await rule("leaving stops a read still going", async open => {
    const { context, page, main, allow } = await ready(open);
    const reads = await hang(context);
    await nextHeld(page, reads);
    const stopped = page.waitForEvent("requestfailed", request => single(new URL(request.url())));
    await main.getByRole("link", { name: "All requests" }).click();
    await stopped;
    await expect(allow).toHaveCount(0);
  });

  await rule("an answer that lands after leaving reads nothing more", async open => {
    const { page, main, allow } = await ready(open);
    const { held, release } = gate();
    desk.answer = async ({ accept }) => { await held; await accept(); };
    await allow.click();
    await main.getByRole("link", { name: "All requests" }).click();
    await main.getByRole("heading", { level: 1, name: "Requests" }).waitFor();
    let reads = 0;
    page.on("request", request => { if (single(new URL(request.url()))) reads++; });
    release();
    await page.getByText("Task decision saved").first().waitFor();
    assert.equal(reads, 0, "the page that was left read it again");
  });

  await rule("the next request can be one whose outcome is unknown", async open => {
    const { main, allow } = await ready(open, request("lost", { state: "OUTCOME_UNKNOWN" }));
    await allow.click();
    await expect(main.getByRole("link", { name: "Next request" })).toHaveAttribute("href", "/approvals/lost");
  });

  await rule("queued is said only while queued", async open => {
    const { page, main, said } = await open();
    put(request("a", { operation: { ...operation, requiresBudgetExtension: true } }));
    desk.answer = async ({ accept }) => { await accept(); move("a", "RUNNING", "3"); };
    await page.goto(`${origin}/approvals/a`);
    await main.getByLabel("Extra tool calls").fill("2");
    await main.getByRole("button", { name: "Add it and carry on" }).click();
    await expect(said).toHaveText("Added to the limit.");
  });

  await rule("a later question answered elsewhere drops the old answer", async open => {
    const { allow, said, read } = await ready(open);
    await allow.click();
    await expect(said).toHaveText("Allowed once.");
    move("a", "WAITING", "5");
    await read();
    await expect(allow).toBeVisible();
    move("a", "DENIED", "6");
    await read();
    await expect(said).toHaveText("This changed while it was open. It has been answered and shows as Denied.");
  });

  await rule("a later question never seen drops the old answer too", async open => {
    const { main, allow, said, read } = await ready(open);
    await allow.click();
    await expect(said).toHaveText("Allowed once.");
    move("a", "DENIED", "6");
    await read();
    await expect(main.locator(".hb-review-state")).toHaveText("Denied");
    await expect(said).not.toContainText("Allowed once.");
  });

  await rule("the failed check line never moves the choices", async open => {
    const { context, page, main, allow, read } = await ready(() => open({ viewport: { width: 390, height: 844 } }));
    const top = async () => (await allow.boundingBox()).y + await page.evaluate(() => scrollY);
    const before = await top(), line = main.getByText("Couldn’t check for changes just now.");
    await context.route(single, away);
    await read();
    await line.waitFor();
    assert.equal(await top(), before, "the choices moved as the line appeared");
    await context.unroute(single);
    await read();
    await expect(line).toHaveCount(0);
    assert.equal(await top(), before, "the choices moved as the line went");
  });

  await rule("a failed read is forgotten once reads work", async open => {
    const { context, allow, said, read } = await ready(open);
    await context.route(single, away);
    desk.answer = ({ route }) => route.fulfill({ status: 500, body: "store busy" });
    await allow.click();
    await expect(said).toContainText("It couldn’t be read since, so check again.");
    await context.unroute(single);
    await read();
    await expect(said).toContainText("It is unchanged and still waiting.");
  });

  const older = async open => {
    const { page, read, settle } = await open({ older: true }), once = page.getByRole("button", { name: "Approve once", exact: true });
    put(request("a"));
    await page.goto(`${origin}/approvals/a`);
    await once.waitFor();
    await settle(once);
    return { page, read, once };
  };

  await rule("the older console drops an error once the request moves on", async open => {
    const { page, read, once } = await older(open);
    desk.answer = ({ route }) => route.fulfill({ status: 409, body: "task revision changed" });
    await once.click();
    const error = page.getByRole("main").getByText(/task revision changed/);
    await error.first().waitFor();
    move("a", "COMPLETED", "3");
    await read();
    await expect(error).toHaveCount(0);
  });

  await rule("the older console says a send failed after leaving", async open => {
    const { page, once } = await older(open);
    const { held, release } = gate();
    desk.answer = async ({ route }) => { await held; await route.fulfill({ status: 409, body: "task revision changed" }); };
    await once.click();
    await page.getByRole("link", { name: "← All tasks" }).click();
    await page.getByRole("link", { name: "Config", exact: true }).click();
    release();
    await page.getByRole("alert").filter({ hasText: "wasn’t taken" }).waitFor();
  });

  await rule("a page with everything answered says so", async open => {
    const { page, main } = await open();
    put(...Array.from({ length: 60 }, (_, i) => request(`r${100 + i}`, { state: i < 50 ? "WAITING" : "DENIED" })));
    await page.goto(`${origin}/approvals?show=needs&after=r149`);
    await main.getByRole("button", { name: "Previous page" }).waitFor();
    await main.getByText("Nothing on this page is waiting on you.").waitFor();
  });

  assert.deepEqual(desk.failures, []);
});
