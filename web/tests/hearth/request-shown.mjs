// How a request is shown, and where reading one leaves you.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { freed, gate, operation, request, requestDesk, settled } from "./helpers/requests.mjs";
import { workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  const desk = requestDesk(browser), { rule, put } = desk;
  const show = async (open, record, options) => {
    const opened = await open(options);
    put(record);
    await opened.page.goto(`${origin}/approvals/${record.id}`);
    return opened;
  };

  const HIDDEN = "The hidden part will run too. Only allow this if you know what it is.";
  await rule("a hidden part is said to be hidden", async open => {
    const { main } = await show(open, request("a", { operation: { ...operation, hasHiddenParts: true } }));
    await main.getByRole("heading", { name: "What will run, with parts hidden" }).waitFor();
    await main.getByText(HIDDEN).waitFor();
    assert.equal(await main.getByRole("heading", { name: "Exactly what will run" }).count(), 0);
  });

  await rule("a hidden part is said above the choices on the older console and in chat", async open => {
    const above = async (page, choice) => {
      const line = page.getByText(HIDDEN);
      await line.waitFor();
      assert.ok((await line.boundingBox()).y < (await choice.boundingBox()).y, "the warning follows the choices");
    };
    // With no parameters, which once lost the line.
    const old = await show(open, request("a", { operation: { ...operation, parameters: undefined, hasHiddenParts: true } }), { older: true });
    await above(old.page, old.page.getByRole("button", { name: "Approve once", exact: true }));
    const { page } = await open(), now = new Date().toISOString();
    const turn = { id: "held", created_at: now, updated_at: now, state: "waiting", event: "needs_confirmation", message: "Read it", data: { promptId: "p1", reason: "Send it?", resource: "https://example.com/?key=[REDACTED]" } };
    await page.route(url => url.pathname === "/v1/chat-turns" && url.searchParams.get("bot") === "quill", route => route.fulfill({ json: { turn } }));
    await page.route(url => url.pathname === "/v1/chat-turns/held", route => route.fulfill({ json: turn }));
    await page.goto(`${origin}/bots/quill`);
    await above(page, page.getByRole("button", { name: "Approve: Send it?" }));
  });

  await rule("the request's words are named as its own, with hidden characters as codes", async open => {
    const { main } = await show(open, request("a", { operation: { ...operation, summary: "Tidy up\nsecond line\u2800", parameters: { note: "a\u3164b" } } }));
    await main.getByText("In the request’s own words").waitFor();
    assert.deepEqual((await main.getByRole("heading", { level: 2 }).allInnerTexts()).filter(text => text.includes("Tidy")), [], "the request's words head the card");
    assert.equal(await main.locator(".hb-review-summary").innerText(), "Tidy up\nsecond line\\u{2800}");
    await expect(main.locator("pre").first()).toContainText("a\\u{3164}b");
  });

  await rule("passwords and keys are never promised to be hidden", async open => {
    const { main } = await show(open, request("a", { operation: { ...operation, parameters: { token: "[REDACTED]" } } }));
    await main.getByText("Some passwords and keys may be hidden.").waitFor();
    assert.equal(await main.getByText("Passwords and keys are hidden.").count(), 0);
  });

  await rule("a question in chat leaves typing alone, and never focuses an answer", async open => {
    const { page, read } = await open();
    put();
    const began = new Date().toISOString(), turn = { id: "held", created_at: began, updated_at: began, state: "running", event: "working", message: "Read it", data: {} };
    let asking = false, answered = 0;
    const now = () => asking ? { ...turn, state: "waiting", event: "needs_confirmation", updated_at: new Date(Date.now() + 1000).toISOString(), data: { promptId: "p1", reason: "Read the notebook\u2800?" } } : turn;
    await page.route(url => url.pathname === "/v1/chat-turns" && url.searchParams.get("bot") === "quill", route => route.fulfill({ json: { turn: now() } }));
    await page.route(url => url.pathname === "/v1/chat-turns/held", route => route.fulfill({ json: now() }));
    await page.route(url => url.pathname.startsWith("/v1/prompts/"), route => { answered++; return route.fulfill({ json: {} }); });
    await page.goto(`${origin}/bots/quill`);
    const composer = page.getByRole("main").locator(".composer textarea");
    await composer.fill("and another");
    asking = true;
    const approve = page.getByRole("button", { name: /^Approve: Read the notebook/ });
    await read();
    await approve.waitFor();
    await page.clock.runFor(100);
    await expect(composer, "a question took focus from typing").toBeFocused();
    await page.keyboard.press("Space");
    assert.equal(answered, 0);
    await expect(approve).toHaveAccessibleName("Approve: Read the notebook\\u{2800}?");
    // With nothing being typed, only the question itself may take focus.
    await composer.fill("");
    await page.reload();
    await approve.waitFor();
    await page.clock.runFor(100);
    assert.equal(await page.evaluate(() => document.activeElement?.tagName === "BUTTON"), false, "focus landed on an answer");
  });

  await rule("the warning stays on screen with the choices, and before them", async open => {
    put(request("a", { untrustedExposure: true, operation: { ...operation, parameters: { body: "line\n".repeat(3), a: 1, b: 2, c: 3, d: 4 } } }));
    await Promise.all([[1440, 900], [1366, 768], [1280, 720], [390, 844]].map(async ([width, height]) => {
      const { page, main, allow } = await open({ viewport: { width, height } });
      await page.goto(`${origin}/approvals/a`);
      await freed(allow);
      const warning = main.locator(".hb-review-warning");
      await allow.scrollIntoViewIfNeeded();
      await expect(warning, `warning out of sight at ${width}x${height}`).toBeInViewport({ ratio: 0.9 });
      assert.ok(await warning.evaluate(el => !!(el.compareDocumentPosition(document.querySelector(".hb-review-decision")) & Node.DOCUMENT_POSITION_FOLLOWING)), "warning follows the choices");
      await expect(allow).toHaveAccessibleDescription(/This turn read untrusted content/);
    }));
  });

  await rule("Back keeps the place in the list", async open => {
    const { page, main } = await open();
    put(...Array.from({ length: 60 }, (_, i) => request(`r${100 + i}`, { operation: { ...operation, summary: `Request number ${i}` } })));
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

  await rule("the hob beside a request is not a choice of hob", async open => {
    const { page, main } = await open();
    put(request("a", { actor: "bot:hazel" }));
    await page.goto(origin);
    const hob = page.getByRole("complementary", { name: "Chat" }).getByRole("heading", { level: 2 });
    const before = await hob.innerText();
    assert.notEqual(before, "Hazel");
    await main.locator('a[href="/approvals/a"]').first().click();
    await expect(hob).toHaveText("Hazel");
    await page.getByRole("link", { name: "Home", exact: true }).first().click();
    await expect(hob).toHaveText(before);
  });

  await rule("Review in the chat beside moves the reader to that request", async open => {
    const { page, main } = await open();
    put(request("a"), request("b"));
    await page.goto(`${origin}/approvals/b`);
    const link = page.getByRole("complementary", { name: "Chat" }).locator('a[href="/approvals/a"]');
    await link.click();
    await page.waitForURL(`${origin}/approvals/a`);
    await expect(main.getByRole("heading", { level: 1 }), "focus stayed off the page").toBeFocused();
    await main.locator("pre").first().waitFor();
    await expect(link, "a link to the request already open").toHaveCount(0);
  });

  await rule("a small request's first choice shows on a phone", async open => {
    const { allow } = await show(open, request("a"), { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
    await allow.waitFor();
    const box = await allow.boundingBox();
    assert.ok(box.y + box.height < 770, `the first choice ends at ${box.y + box.height}`);
  });

  await rule("a second notice is not shaded by the heading", async open => {
    const { page, main, allow } = await open();
    put(request("a"), request("b"));
    const { held, release } = gate();
    desk.answer = async ({ route }) => { await held; await route.fulfill({ status: 409, body: "no" }); };
    await page.goto(`${origin}/approvals/a`);
    await freed(allow);
    await allow.click();
    await main.getByRole("link", { name: "All requests" }).first().click();
    await main.locator('a[href="/approvals/b"]').click();
    await freed(allow);
    await allow.click();
    await page.getByRole("link", { name: "Home", exact: true }).first().click();
    release();
    const notices = page.locator(".hb-decision-notices > *");
    await expect(notices).toHaveCount(2);
    const shade = async i => {
      const box = await notices.nth(i).boundingBox();
      return page.screenshot({ clip: { x: Math.round(box.x + box.width * 0.45), y: Math.round(box.y) + 3, width: 8, height: 4 } });
    };
    await settled(main);
    assert.ok((await shade(0)).equals(await shade(1)), "the second notice is darker than the first");
  });

  await rule("the request's words start their own line on Jobs", async open => {
    const { page, main } = await open();
    put(request("a"));
    await page.goto(`${origin}/jobs`);
    const row = main.getByRole("link", { name: "Quill needs your approval" });
    await row.waitFor();
    assert.match(await row.locator(".hb-job-words > span").innerText(), /own words:\nOpen the pricing page/);
  });

  assert.deepEqual(desk.failures, []);
});
