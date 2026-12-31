// The rules that keep a request from being answered unread, and say only what is known.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

const waiting = "TASK_APPROVAL_STATE_WAITING";
const base = (id, fields) => ({ id, actor: "bot:pip", revision: "1", state: waiting, createdAt: "2026-12-09T11:00:00Z", ...fields });
const operation = { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page", grantable: true, labels: ["reads"], parameters: { url: "https://example.com/prices" } };
const after = ms => new Promise(resolve => setTimeout(resolve, ms));

await workshop(async ({ browser, origin }) => {
  let records = [], posted = [], onAction;
  const put = (...list) => { records = list; posted = []; onAction = undefined; };
  const find = id => records.find(record => record.id === id);
  const move = (id, state, revision = "2") => { records = records.map(record => record.id === id ? { ...record, revision, state: `TASK_APPROVAL_STATE_${state}` } : record); return find(id); };
  const idOf = url => decodeURIComponent(new URL(url).pathname.split("/")[3]);
  async function open(options = {}) {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    context.setDefaultTimeout(5000);
    await context.route(url => url.pathname === "/v1/task-approvals", route => route.fulfill({ json: { records } }));
    await context.route(url => /^\/v1\/task-approvals\/[^/]+$/.test(url.pathname), route => {
      const record = find(idOf(route.request().url()));
      return route.fulfill(record ? { json: { record } } : { status: 404, json: { error: "not found" } });
    });
    await context.route(url => /^\/v1\/task-approvals\/[^/]+\/\w+$/.test(url.pathname), async route => {
      const id = idOf(route.request().url());
      posted.push(id);
      if (onAction) return onAction(route, id);
      return route.fulfill({ json: { record: move(id, "READY") } });
    });
    const page = await context.newPage();
    return { context, page, main: page.getByRole("main") };
  }
  const allow = main => main.getByRole("button", { name: "Allow once", exact: true });
  const freed = main => expect(allow(main)).not.toHaveAttribute("aria-disabled", "true");
  // A real press where the control is, whatever it says about itself.
  async function press(page, locator, touch) {
    await locator.waitFor();
    await locator.scrollIntoViewIfNeeded();
    const box = await locator.boundingBox(), x = box.x + box.width / 2, y = box.y + box.height / 2;
    if (touch) await page.touchscreen.tap(x, y);
    else await page.mouse.click(x, y);
  }

  const failures = [];
  async function rule(name, check) {
    let opened;
    try {
      await check(async options => (opened = await open(options)));
    } catch (error) {
      failures.push(`${name}: ${error.message.split("\n").slice(0, 3).join(" ")}`);
    }
    await opened?.context.close();
  }

  await rule("S2 next request", async open => {
    const { page, main } = await open();
    put(base("a", { operation }), base("b", { operation }));
    await page.goto(`${origin}/approvals/a`);
    await freed(main);
    await press(page, allow(main));
    const next = main.getByRole("link", { name: "Next request", exact: true });
    await next.waitFor();
    posted = [];
    await press(page, next);
    await page.waitForURL(`${origin}/approvals/b`);
    await press(page, allow(main));
    await after(300);
    assert.deepEqual(posted, [], "a press straight after Next request answered it");
    await expect(allow(main)).toHaveAccessibleDescription(/presses are ignored/);
    await allow(main).focus();
    await freed(main);
    await expect(allow(main), "focus left the choice as it became free").toBeFocused();
    await allow(main).click();
    await expect.poll(() => posted).toEqual(["b"]);
  });

  await rule("S2 double tap from the list, reload and Back", async open => {
    const { page, main } = await open({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
    put(base("a", { operation }));
    await page.goto(`${origin}/approvals`);
    await press(page, main.getByRole("link", { name: /^Review:/ }), true);
    await press(page, allow(main), true);
    await after(300);
    assert.deepEqual(posted, [], "a double tap from the list answered it");
    await page.reload();
    await press(page, allow(main), true);
    await main.getByRole("link", { name: "All requests" }).click();
    await page.goBack();
    await press(page, allow(main), true);
    await after(300);
    assert.deepEqual(posted, [], "a press on a request just shown answered it");
  });

  await rule("S1 hidden parts", async open => {
    const { page, main } = await open();
    put(base("a", { operation: { ...operation, hasHiddenParts: true } }));
    await page.goto(`${origin}/approvals/a`);
    await main.getByRole("heading", { name: "What will run, with parts hidden" }).waitFor();
    await main.getByText("The hidden part will run too. Only allow this if you know what it is.").waitFor();
    assert.equal(await main.getByRole("heading", { name: "Exactly what will run" }).count(), 0);
  });

  await rule("S4 S5 the request's words and hidden characters", async open => {
    const { page, main } = await open();
    put(base("a", { operation: { ...operation, summary: "Tidy up\nsecond line\u2800", parameters: { note: "a\u3164b" } } }));
    await page.goto(`${origin}/approvals/a`);
    await main.getByText("In the request’s own words").waitFor();
    assert.deepEqual(await main.getByRole("heading", { level: 2 }).allInnerTexts().then(all => all.filter(text => text.includes("Tidy"))), [], "the request's words head the card");
    assert.equal(await main.locator(".hb-review-summary").innerText(), "Tidy up\nsecond line\\u{2800}");
    await expect(main.locator("pre").first()).toContainText("a\\u{3164}b");
  });

  await rule("S7 wording", async open => {
    const { page, main } = await open();
    put(base("a", { operation: { ...operation, parameters: { token: "[REDACTED]" } } }));
    await page.goto(`${origin}/approvals/a`);
    await main.getByText("Some passwords and keys may be hidden.").waitFor();
    assert.equal(await main.getByText("Passwords and keys are hidden.").count(), 0);
  });

  await rule("S3 a question in chat", async open => {
    const { page } = await open();
    put();
    const turn = { id: "held", created_at: new Date().toISOString(), updated_at: new Date().toISOString(), state: "running", event: "working", message: "Read it", data: {} };
    let asking = false, answered = 0;
    const now = () => asking ? { ...turn, state: "waiting", event: "needs_confirmation", updated_at: new Date(Date.now() + 1000).toISOString(), data: { promptId: "p1", reason: "Read the notebook\u2800?" } } : turn;
    await page.route(url => url.pathname === "/v1/chat-turns" && url.searchParams.get("bot") === "pip", route => route.fulfill({ json: { turn: now() } }));
    await page.route(url => url.pathname === "/v1/chat-turns/held", route => route.fulfill({ json: now() }));
    await page.route(url => url.pathname.startsWith("/v1/prompts/"), route => { answered++; return route.fulfill({ json: {} }); });
    await page.goto(`${origin}/bots/pip`);
    const composer = page.getByRole("main").locator(".composer textarea");
    await composer.fill("and another");
    asking = true;
    const approve = page.getByRole("button", { name: /^Approve: Read the notebook/ });
    await approve.waitFor({ timeout: 10_000 });
    await after(100);
    await expect(composer, "a question took focus from typing").toBeFocused();
    await page.keyboard.press("Space");
    assert.equal(answered, 0);
    await expect(approve).toHaveAccessibleName("Approve: Read the notebook\\u{2800}?");
    // With nothing being typed, the question itself may take focus, never an answer.
    await composer.fill("");
    await page.reload();
    await approve.waitFor({ timeout: 10_000 });
    await after(100);
    assert.equal(await page.evaluate(() => document.activeElement?.tagName === "BUTTON"), false, "focus landed on an answer");
  });

  await rule("S3 presses on a question just shown", async open => {
    const { page } = await open();
    put();
    const turn = { id: "held", created_at: new Date().toISOString(), updated_at: new Date().toISOString(), state: "waiting", event: "needs_confirmation", message: "Read it", data: { promptId: "p1", reason: "Read the notebook?" } };
    let answered = 0;
    await page.route(url => url.pathname === "/v1/chat-turns" && url.searchParams.get("bot") === "pip", route => route.fulfill({ json: { turn } }));
    await page.route(url => url.pathname === "/v1/chat-turns/held", route => route.fulfill({ json: turn }));
    await page.route(url => url.pathname.startsWith("/v1/prompts/"), route => { answered++; return route.fulfill({ json: {} }); });
    await page.goto(`${origin}/bots/pip`);
    const approve = page.getByRole("button", { name: "Approve: Read the notebook?" });
    await press(page, approve);
    await after(200);
    assert.equal(answered, 0, "a question was answered as it appeared");
    await expect(approve).not.toHaveAttribute("aria-disabled", "true");
    await approve.click();
    await expect.poll(() => answered).toBe(1);
  });

  await rule("C1 a lost reply", async open => {
    const { page, main } = await open();
    put(base("a", { operation }));
    onAction = (route, id) => { move(id, "READY"); return route.abort(); };
    await page.goto(`${origin}/approvals/a`);
    await freed(main);
    await allow(main).click();
    await expect(main.locator(".hb-review-said")).toHaveText("Your answer was sent, but no reply came back. It has been answered and shows as Queued.");
  });

  await rule("C1 answered elsewhere", async open => {
    const { page, main } = await open();
    put(base("a", { operation }));
    await page.goto(`${origin}/approvals/a`);
    await allow(main).waitFor();
    move("a", "DENIED");
    await expect(main.locator(".hb-review-said")).toHaveText("This changed while it was open. It has been answered and shows as Denied.", { timeout: 8000 });
  });

  await rule("C2 left while sending", async open => {
    const { page, main } = await open();
    put(base("a", { operation }));
    let release;
    const held = new Promise(resolve => { release = resolve; });
    onAction = async route => { await held; await route.fulfill({ status: 409, json: { error: "task revision changed" } }); };
    await page.goto(`${origin}/approvals/a`);
    await freed(main);
    await allow(main).click();
    await main.getByRole("link", { name: "All requests" }).click();
    await main.getByRole("link", { name: /^Review:/ }).click();
    await expect(main.locator(".hb-review-said")).toHaveText("Sending…");
    await after(1200);
    await expect(allow(main), "choices came back while still sending").toHaveAttribute("aria-disabled", "true");
    await main.getByRole("link", { name: "All requests" }).click();
    release();
    await main.getByRole("alert").filter({ hasText: "Open the pricing page" }).filter({ hasText: "wasn’t taken" }).waitFor();
  });

  await rule("C3 the warning stays with the choices", async open => {
    put(base("a", { untrustedExposure: true, operation: { ...operation, parameters: { body: "line\n".repeat(3), a: 1, b: 2, c: 3, d: 4 } } }));
    for (const viewport of [{ width: 1440, height: 900 }, { width: 1366, height: 768 }, { width: 1280, height: 720 }, { width: 390, height: 844 }]) {
      const { context, page, main } = await open({ viewport });
      await page.goto(`${origin}/approvals/a`);
      await freed(main);
      const warning = main.locator(".hb-review-warning");
      await allow(main).scrollIntoViewIfNeeded();
      await expect(warning, `warning out of sight at ${viewport.width}x${viewport.height}`).toBeInViewport({ ratio: 0.9 });
      assert.ok(await warning.evaluate(el => !!(el.compareDocumentPosition(document.querySelector(".hb-review-decision")) & Node.DOCUMENT_POSITION_FOLLOWING)), "warning follows the choices");
      await expect(allow(main)).toHaveAccessibleDescription(/This turn read untrusted content/);
      await context.close();
    }
  });

  await rule("C4 Back keeps the place in the list", async open => {
    const { page, main } = await open();
    put(...Array.from({ length: 60 }, (_, i) => base(`r${100 + i}`, { operation: { ...operation, summary: `Request number ${i}` } })));
    await page.goto(`${origin}/approvals`);
    await main.getByRole("button", { name: /^Needs you 60/ }).click();
    await main.getByRole("button", { name: "Next page" }).click();
    const row = main.getByRole("link", { name: /^Review: Request number 55,/ });
    await expect(main.getByRole("link", { name: /^Review: Request number 50,/ })).toBeFocused();
    await row.click();
    await main.locator("pre").first().waitFor();
    await page.goBack();
    assert.equal(new URL(page.url()).search, "?show=needs&after=r149");
    await expect(row).toBeFocused();
    await main.getByRole("button", { name: "Previous page" }).click();
    await main.getByRole("link", { name: /^Review: Request number 0,/ }).waitFor();
  });

  await rule("C5 the hob beside a request is not a choice", async open => {
    const { page, main } = await open();
    put(base("a", { actor: "bot:fern", operation }));
    await page.goto(origin);
    const hob = page.getByRole("complementary", { name: "Chat" }).getByRole("heading", { level: 2 });
    const before = await hob.innerText();
    assert.notEqual(before, "Fern");
    await main.locator('a[href="/approvals/a"]').first().click();
    await expect(hob).toHaveText("Fern");
    await page.getByRole("link", { name: "Home", exact: true }).first().click();
    await expect(hob).toHaveText(before);
  });

  await rule("C6 Review in the chat panel", async open => {
    const { page, main } = await open();
    put(base("a", { operation }), base("b", { operation }));
    await page.goto(`${origin}/approvals/b`);
    const panel = page.getByRole("complementary", { name: "Chat" });
    await panel.locator('a[href="/approvals/a"]').click();
    await page.waitForURL(`${origin}/approvals/a`);
    await expect(main.getByRole("heading", { level: 1 }), "focus stayed off the page").toBeFocused();
    await main.locator("pre").first().waitFor();
    await expect(panel.locator('a[href="/approvals/a"]'), "a link to the request already open").toHaveCount(0);
  });

  await rule("C7 C17 a failed read keeps what was read", async open => {
    const { context, page, main } = await open();
    put(base("a", { operation }));
    await page.goto(`${origin}/approvals`);
    await main.getByRole("link", { name: /^Review:/ }).waitFor();
    await context.route(url => url.pathname === "/v1/task-approvals", route => route.fulfill({ status: 503, body: "unavailable" }));
    await main.getByRole("button", { name: "Refresh" }).click();
    await main.getByText("Couldn’t read all requests just now.").waitFor();
    await expect(main.getByRole("link", { name: /^Review:/ })).toHaveCount(1);
  });

  await rule("C12 the next request can be one whose outcome is unknown", async open => {
    const { page, main } = await open();
    put(base("a", { operation }), base("lost", { state: "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN", operation }));
    await page.goto(`${origin}/approvals/a`);
    await freed(main);
    await allow(main).click();
    await expect(main.getByRole("link", { name: "Next request" })).toHaveAttribute("href", "/approvals/lost");
  });

  await rule("C10 a failed first read says only that", async open => {
    const { context, page, main } = await open();
    put();
    await context.route(url => url.pathname === "/v1/task-approvals/a", route => route.fulfill({ status: 503, body: "unavailable" }));
    await page.goto(`${origin}/approvals/a`);
    await main.getByRole("heading", { name: "Couldn’t load this request" }).waitFor();
    assert.equal(await main.getByText("Nothing has been decided.").count(), 0);
  });

  await rule("C11 queued is said only while queued", async open => {
    const { page, main } = await open();
    put(base("a", { operation: { ...operation, requiresBudgetExtension: true } }));
    onAction = (route, id) => {
      const record = move(id, "READY");
      move(id, "RUNNING", "3");
      return route.fulfill({ json: { record } });
    };
    await page.goto(`${origin}/approvals/a`);
    await main.getByLabel("Extra tool calls").fill("2");
    const add = main.getByRole("button", { name: "Add it and carry on" });
    await expect(add).not.toHaveAttribute("aria-disabled", "true");
    await add.click();
    await expect(main.locator(".hb-review-said")).toHaveText("Added to the limit.", { timeout: 8000 });
  });

  await rule("C20 a small request's first choice shows on a phone", async open => {
    const { page, main } = await open({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
    put(base("a", { operation }));
    await page.goto(`${origin}/approvals/a`);
    await allow(main).waitFor();
    const box = await allow(main).boundingBox();
    assert.ok(box.y + box.height < 770, `the first choice ends at ${box.y + box.height}`);
  });

  // A press counts only if it began once the request had been shown a moment.
  const shownAt = async open => {
    const opened = await open();
    put(base("a", { operation }));
    await opened.page.goto(`${origin}/approvals/a`);
    await allow(opened.main).waitFor();
    return opened;
  };
  const centre = async locator => { const box = await locator.boundingBox(); return [box.x + box.width / 2, box.y + box.height / 2]; };
  const repeats = async page => { for (let i = 0; i < 14; i++) { await page.keyboard.down("Enter"); await after(100); } await page.keyboard.up("Enter"); };
  const swap = async main => {
    records = records.map(record => ({ ...record, revision: "2", operation: { ...operation, resource: "https://swapped.example" } }));
    await expect(main.locator("pre").first()).toContainText("swapped", { timeout: 8000 });
  };
  const freshPressWorks = async (page, main) => {
    await freed(main);
    await allow(main).focus();
    await page.keyboard.press("Enter");
    await expect.poll(() => posted.length).toBe(1);
  };

  await rule("B1 Enter held from the first moment", async open => {
    const { page, main } = await shownAt(open);
    await allow(main).focus();
    await repeats(page);
    assert.deepEqual(posted, [], "a held Enter answered");
    await freshPressWorks(page, main);
  });

  await rule("B1 Space pressed while held", async open => {
    const { page, main } = await shownAt(open);
    await allow(main).focus();
    await page.keyboard.down("Space");
    await after(1300);
    await page.keyboard.up("Space");
    await after(200);
    assert.deepEqual(posted, [], "Space let go after the hold answered");
    await freshPressWorks(page, main);
  });

  await rule("B1 mouse pressed while held", async open => {
    const { page, main } = await shownAt(open);
    await page.mouse.move(...await centre(allow(main)));
    await page.mouse.down();
    await after(1300);
    await page.mouse.up();
    await after(200);
    assert.deepEqual(posted, [], "a mouse button let go after the hold answered");
    await allow(main).click();
    await expect.poll(() => posted.length).toBe(1);
  });

  await rule("B1 touch begun while held", async open => {
    const { context, page, main } = await open({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
    put(base("a", { operation }));
    await page.goto(`${origin}/approvals/a`);
    await allow(main).waitFor();
    await allow(main).scrollIntoViewIfNeeded();
    const [x, y] = await centre(allow(main)), finger = await context.newCDPSession(page);
    // Lifted soon enough to stay a tap, but after the hold.
    await after(750);
    await finger.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] });
    await after(400);
    await finger.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    await after(300);
    assert.deepEqual(posted, [], "a touch lifted after the hold answered");
    await page.touchscreen.tap(x, y);
    await expect.poll(() => posted.length).toBe(1);
  });

  await rule("B1 the request changes under a held key", async open => {
    const { page, main } = await shownAt(open);
    await freed(main);
    await allow(main).focus();
    await page.keyboard.down("Space");
    await swap(main);
    await after(1200);
    await page.keyboard.up("Space");
    await after(200);
    assert.deepEqual(posted, [], "a key held across the change answered");
    await freshPressWorks(page, main);
  });

  await rule("B1 the request changes under a held mouse button", async open => {
    const { page, main } = await shownAt(open);
    await freed(main);
    await page.mouse.move(...await centre(allow(main)));
    await page.mouse.down();
    await swap(main);
    await after(1200);
    await page.mouse.move(...await centre(allow(main)));
    await page.mouse.up();
    await after(200);
    assert.deepEqual(posted, [], "a button held across the change answered");
  });

  await rule("B1 a changed request seen for the first time on return to the tab", async open => {
    const { page, main } = await shownAt(open);
    await freed(main);
    const seen = hidden => page.evaluate(hidden => {
      Object.defineProperty(document, "visibilityState", { configurable: true, value: hidden ? "hidden" : "visible" });
      document.dispatchEvent(new Event("visibilitychange"));
    }, hidden);
    await seen(true);
    await swap(main);
    await after(1200);
    await seen(false);
    await page.mouse.click(...await centre(allow(main)));
    await after(200);
    assert.deepEqual(posted, [], "a press on return answered");
    await freed(main);
    await allow(main).click();
    await expect.poll(() => posted.length).toBe(1);
  });

  await rule("B1 a press dragged away leaves nothing stuck", async open => {
    const { page, main } = await shownAt(open);
    await page.mouse.move(...await centre(allow(main)));
    await page.mouse.down();
    await page.mouse.move(1, 1);
    await page.mouse.up();
    await freed(main);
    // A screen reader clicks with no key or pointer behind it.
    await allow(main).evaluate(button => button.click());
    await expect.poll(() => posted.length, "a screen reader's press was never taken").toBe(1);
  });

  await rule("B1 a question in chat", async open => {
    const { page } = await open();
    put();
    const turn = { id: "held", created_at: new Date().toISOString(), updated_at: new Date().toISOString(), state: "waiting", event: "needs_confirmation", message: "Read it", data: { promptId: "p1", reason: "Read the notebook?" } };
    let answered = 0;
    await page.route(url => url.pathname === "/v1/chat-turns" && url.searchParams.get("bot") === "pip", route => route.fulfill({ json: { turn } }));
    await page.route(url => url.pathname === "/v1/chat-turns/held", route => route.fulfill({ json: turn }));
    await page.route(url => url.pathname.startsWith("/v1/prompts/"), route => { answered++; return route.fulfill({ json: {} }); });
    await page.goto(`${origin}/bots/pip`);
    const approve = page.getByRole("button", { name: "Approve: Read the notebook?" });
    await approve.focus();
    await repeats(page);
    assert.equal(answered, 0, "a held Enter answered the question");
    await page.reload();
    await approve.waitFor();
    await page.mouse.move(...await centre(approve));
    await page.mouse.down();
    await after(1300);
    await page.mouse.up();
    await after(200);
    assert.equal(answered, 0, "a button let go after the hold answered the question");
    await approve.click();
    await expect.poll(() => answered).toBe(1);
  });

  const older = async open => {
    const opened = await open();
    await opened.context.route(url => url.pathname === "/v1/capabilities", route => route.fulfill({ json: { hearth: false, compute: { available: true }, "compute-teams": { enabled: true } } }));
    return opened;
  };
  const once = page => page.getByRole("button", { name: "Approve once", exact: true });

  await rule("B1 the older console", async open => {
    const { page } = await older(open);
    put(base("a", { operation }));
    await page.goto(`${origin}/approvals`);
    await once(page).focus();
    await repeats(page);
    assert.deepEqual(posted, [], "a held Enter answered on the older console");
    await expect(once(page)).not.toHaveAttribute("aria-disabled", "true");
    await page.keyboard.press("Enter");
    await expect.poll(() => posted.length).toBe(1);
  });

  await rule("B2 a later question answered elsewhere", async open => {
    const { page, main } = await open();
    put(base("a", { operation }));
    await page.goto(`${origin}/approvals/a`);
    await freed(main);
    await allow(main).click();
    const said = main.locator(".hb-review-said");
    await expect(said).toHaveText("Allowed once.");
    move("a", "WAITING", "5");
    await expect(allow(main)).toBeVisible({ timeout: 8000 });
    move("a", "DENIED", "6");
    await expect(said).toHaveText("This changed while it was open. It has been answered and shows as Denied.", { timeout: 8000 });
  });

  await rule("B2 a later question never seen", async open => {
    const { page, main } = await open();
    put(base("a", { operation }));
    await page.goto(`${origin}/approvals/a`);
    await freed(main);
    await allow(main).click();
    await expect(main.locator(".hb-review-said")).toHaveText("Allowed once.");
    move("a", "DENIED", "6");
    await expect(main.locator(".hb-review-state")).toHaveText("Denied", { timeout: 8000 });
    await expect(main.locator(".hb-review-said")).not.toContainText("Allowed once.");
  });

  await rule("F1 the failed check line never moves the choices", async open => {
    const { context, page, main } = await open({ viewport: { width: 390, height: 844 } });
    put(base("a", { operation }));
    await page.goto(`${origin}/approvals/a`);
    await freed(main);
    const top = async () => (await allow(main).boundingBox()).y + await page.evaluate(() => scrollY);
    const before = await top();
    const single = url => url.pathname === "/v1/task-approvals/a";
    await context.route(single, route => route.fulfill({ status: 503, body: "unavailable" }));
    const line = main.getByText("Couldn’t check for changes just now.");
    await line.waitFor({ timeout: 8000 });
    assert.equal(await top(), before, "the choices moved as the line appeared");
    await context.unroute(single);
    await expect(line).toHaveCount(0, { timeout: 8000 });
    assert.equal(await top(), before, "the choices moved as the line went");
  });

  await rule("F3 a failed read is forgotten once reads work", async open => {
    const { context, page, main } = await open();
    put(base("a", { operation }));
    await page.goto(`${origin}/approvals/a`);
    await freed(main);
    const single = url => url.pathname === "/v1/task-approvals/a";
    await context.route(single, route => route.fulfill({ status: 503, body: "unavailable" }));
    onAction = route => route.fulfill({ status: 500, body: "store busy" });
    await allow(main).click();
    const said = main.locator(".hb-review-said");
    await expect(said).toContainText("It couldn’t be read since, so check again.");
    await context.unroute(single);
    await expect(said).toContainText("It is unchanged and still waiting.", { timeout: 8000 });
  });

  await rule("F4 the older console drops an error once the request moves on", async open => {
    const { page } = await older(open);
    put(base("a", { operation }));
    onAction = route => route.fulfill({ status: 409, body: "task revision changed" });
    await page.goto(`${origin}/approvals/a`);
    await expect(once(page)).not.toHaveAttribute("aria-disabled", "true");
    await once(page).click();
    const error = page.getByRole("main").getByText(/task revision changed/);
    await error.first().waitFor();
    move("a", "COMPLETED", "3");
    await expect(error).toHaveCount(0, { timeout: 8000 });
  });

  await rule("F4 the older console says a send failed after leaving", async open => {
    const { page } = await older(open);
    put(base("a", { operation }));
    let release;
    const held = new Promise(resolve => { release = resolve; });
    onAction = async route => { await held; await route.fulfill({ status: 409, body: "task revision changed" }); };
    await page.goto(`${origin}/approvals/a`);
    await expect(once(page)).not.toHaveAttribute("aria-disabled", "true");
    await once(page).click();
    await page.getByRole("link", { name: "← All tasks" }).click();
    await page.getByRole("link", { name: "Config", exact: true }).click();
    release();
    await page.getByRole("alert").filter({ hasText: "wasn’t taken" }).waitFor();
  });

  await rule("F5 a page with everything answered says so", async open => {
    const { page, main } = await open();
    put(...Array.from({ length: 60 }, (_, i) => base(`r${100 + i}`, { state: i < 50 ? waiting : "TASK_APPROVAL_STATE_DENIED", operation })));
    await page.goto(`${origin}/approvals?show=needs&after=r149`);
    await main.getByRole("button", { name: "Previous page" }).waitFor();
    await main.getByText("Nothing on this page is waiting on you.").waitFor();
  });

  await rule("M4 a second notice is not shaded by the heading", async open => {
    const { page, main } = await open();
    put(base("a", { operation }), base("b", { operation }));
    let release;
    const held = new Promise(resolve => { release = resolve; });
    onAction = async route => { await held; await route.fulfill({ status: 409, body: "no" }); };
    await page.goto(`${origin}/approvals/a`);
    await freed(main);
    await allow(main).click();
    await main.getByRole("link", { name: "All requests" }).first().click();
    await main.locator('a[href="/approvals/b"]').click();
    await freed(main);
    await allow(main).click();
    await page.getByRole("link", { name: "Home", exact: true }).first().click();
    release();
    const notices = page.locator(".hb-decision-notices > *");
    await expect(notices).toHaveCount(2);
    await after(600);
    const shade = async i => {
      const box = await notices.nth(i).boundingBox();
      return page.screenshot({ clip: { x: Math.round(box.x + box.width * 0.45), y: Math.round(box.y) + 3, width: 8, height: 4 } });
    };
    assert.ok((await shade(0)).equals(await shade(1)), "the second notice is darker than the first");
  });

  await rule("M5 the request's words start their own line on Jobs", async open => {
    const { page, main } = await open();
    put(base("a", { operation }));
    await page.goto(`${origin}/jobs`);
    const row = main.getByRole("link", { name: "Pip needs your approval" });
    await row.waitFor();
    assert.match(await row.locator(".hb-job-words > span").innerText(), /own words:\nOpen the pricing page/);
  });

  assert.deepEqual(failures, []);
});
