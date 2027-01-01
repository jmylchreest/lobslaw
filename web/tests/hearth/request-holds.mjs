// A press counts only once a request has been shown a moment.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { freed, operation, pause, request, requestDesk } from "./helpers/requests.mjs";
import { workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  const desk = requestDesk(browser), { rule, put, ids } = desk;
  const phone = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
  const centre = async control => { const box = await control.boundingBox(); return [box.x + box.width / 2, box.y + box.height / 2]; };
  // A real press where the control is, whatever it says about itself.
  async function press(page, control, touch) {
    // Clear of the phone's bottom bar, which would take the press.
    await control.evaluate(el => el.scrollIntoView({ block: "center" }));
    const [x, y] = await centre(control);
    assert.ok(await control.evaluate((el, [x, y]) => el.contains(document.elementFromPoint(x, y)), [x, y]), "something covers what is pressed");
    if (touch) await page.touchscreen.tap(x, y);
    else await page.mouse.click(x, y);
  }
  // A release is noticed a tick later.
  const nothingSent = async (page, why) => { await page.clock.runFor(50); await pause(200); assert.deepEqual(desk.posted, [], why); };
  // Time stands still, so a check decides when the moment ends.
  const shown = async (open, options) => {
    const opened = await open({ still: true, ...options });
    put(request("a"));
    await opened.page.goto(`${origin}/approvals/a`);
    await opened.shows(opened.allow);
    await expect(opened.allow).toHaveAttribute("aria-disabled", "true");
    return opened;
  };
  const enterHeld = async (page, control, settle) => {
    await control.focus();
    for (let i = 0; i < 3; i++) await page.keyboard.down("Enter");
    await settle(control);
    for (let i = 0; i < 3; i++) await page.keyboard.down("Enter");
    await page.keyboard.up("Enter");
  };
  const freshPressWorks = async (page, allow) => {
    await allow.focus();
    await page.keyboard.press("Enter");
    await expect.poll(ids).toEqual(["a"]);
  };

  await rule("a press straight after Next request is ignored", async open => {
    const { page, main, allow, shows, settle } = await shown(open);
    put(request("a"), request("b"));
    await settle(allow);
    await press(page, allow);
    const next = main.getByRole("link", { name: "Next request", exact: true });
    await shows(next);
    desk.posted = [];
    await press(page, next);
    await page.waitForURL(`${origin}/approvals/b`);
    await shows(allow);
    await press(page, allow);
    await nothingSent(page, "a press straight after Next request answered it");
    await expect(allow).toHaveAccessibleDescription(/presses are ignored/);
    await allow.focus();
    await settle(allow);
    await expect(allow, "focus left the choice as it became free").toBeFocused();
    await allow.click();
    await expect.poll(ids).toEqual(["b"]);
  });

  await rule("a double tap from the list, a reload and Back all start the moment again", async open => {
    const { page, main, allow, shows, settle } = await open({ still: true, ...phone });
    put(request("a"));
    await page.goto(`${origin}/approvals`);
    const row = main.getByRole("link", { name: /^Review:/ });
    await shows(row);
    await press(page, row, true);
    await shows(allow);
    await press(page, allow, true);
    await nothingSent(page, "a double tap from the list answered it");
    await settle(allow);
    await page.reload();
    await shows(allow);
    await press(page, allow, true);
    await settle(allow);
    await main.getByRole("link", { name: "All requests" }).click();
    await shows(row);
    await page.goBack();
    await shows(allow);
    await press(page, allow, true);
    await nothingSent(page, "a press on a request just shown answered it");
  });

  await rule("Enter held from the first moment", async open => {
    const { page, allow, settle } = await shown(open);
    await enterHeld(page, allow, settle);
    await nothingSent(page, "a held Enter answered");
    await freshPressWorks(page, allow);
  });

  await rule("Space pressed early and let go later", async open => {
    const { page, allow, settle } = await shown(open);
    await allow.focus();
    await page.keyboard.down("Space");
    await settle(allow);
    await page.keyboard.up("Space");
    await nothingSent(page, "Space let go after the hold answered");
    await freshPressWorks(page, allow);
  });

  await rule("letting go of another key does not free a held one", async open => {
    const { page, allow, settle } = await shown(open);
    await allow.focus();
    await page.keyboard.down("Space");
    await page.keyboard.press("Shift");
    await page.clock.runFor(50);
    await settle(allow);
    await page.keyboard.up("Space");
    await nothingSent(page, "Space held from the first moment answered");
    await freshPressWorks(page, allow);
  });

  await rule("a mouse button pressed early and let go later", async open => {
    const { page, allow, settle } = await shown(open);
    await page.mouse.move(...await centre(allow));
    await page.mouse.down();
    await settle(allow);
    await page.mouse.up();
    await nothingSent(page, "a mouse button let go after the hold answered");
    await allow.click();
    await expect.poll(ids).toEqual(["a"]);
  });

  await rule("a touch begun early and lifted later", async open => {
    const { context, page, allow, settle } = await shown(open, phone);
    await allow.scrollIntoViewIfNeeded();
    const [x, y] = await centre(allow), finger = await context.newCDPSession(page);
    await finger.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] });
    await settle(allow);
    await finger.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    await nothingSent(page, "a touch lifted after the hold answered");
    await page.touchscreen.tap(x, y);
    await expect.poll(ids).toEqual(["a"]);
  });

  await rule("a press dragged away leaves nothing stuck", async open => {
    const { page, allow, settle } = await shown(open);
    await page.mouse.move(...await centre(allow));
    await page.mouse.down();
    await page.mouse.move(1, 1);
    await page.mouse.up();
    await settle(allow);
    // A screen reader clicks with no key or pointer behind it.
    await allow.evaluate(button => button.click());
    await expect.poll(ids, "a screen reader's press was never taken").toEqual(["a"]);
  });

  const swap = async ({ main, read }) => {
    desk.move("a", "WAITING", "2", { operation: { ...operation, resource: "https://swapped.example" } });
    await read();
    await expect(main.locator("pre").first()).toContainText("swapped");
  };

  await rule("a press straight after the request changes", async open => {
    const opened = await shown(open), { page, allow, settle } = opened;
    await settle(allow);
    await swap(opened);
    await press(page, allow);
    await nothingSent(page, "a press landed on a request that had just changed");
    await settle(allow);
    await allow.click();
    await expect.poll(ids).toEqual(["a"]);
  });

  await rule("the request changes under a held key", async open => {
    const opened = await shown(open), { page, allow, settle } = opened;
    await settle(allow);
    await allow.focus();
    await page.keyboard.down("Space");
    await swap(opened);
    await settle(allow);
    await page.keyboard.up("Space");
    await nothingSent(page, "a key held across the change answered");
    await freshPressWorks(page, allow);
  });

  await rule("the request changes under a held mouse button", async open => {
    const opened = await shown(open), { page, allow, settle } = opened;
    await settle(allow);
    await page.mouse.move(...await centre(allow));
    await page.mouse.down();
    await swap(opened);
    await settle(allow);
    await page.mouse.move(...await centre(allow));
    await page.mouse.up();
    await nothingSent(page, "a button held across the change answered");
  });

  await rule("a changed request seen for the first time on return to the tab", async open => {
    const opened = await shown(open), { page, allow, settle } = opened;
    await settle(allow);
    const seen = hidden => page.evaluate(hidden => {
      Object.defineProperty(document, "visibilityState", { configurable: true, value: hidden ? "hidden" : "visible" });
      document.dispatchEvent(new Event("visibilitychange"));
    }, hidden);
    await seen(true);
    await swap(opened);
    await page.clock.runFor(2000);
    await seen(false);
    await page.mouse.click(...await centre(allow));
    await nothingSent(page, "a press on return answered");
    // About a second, no less and little more.
    await page.clock.runFor(800);
    await expect(allow, "the moment was cut short").toHaveAttribute("aria-disabled", "true");
    await page.clock.runFor(200);
    await freed(allow);
    await allow.click();
    await expect.poll(ids).toEqual(["a"]);
  });

  await rule("a failed answer holds the choices again, and so does anything that moves them", async open => {
    const { page, main, allow, said, settle } = await shown(open, phone);
    await settle(allow);
    desk.answer = ({ route }) => route.fulfill({ status: 500, json: { error: "the store is busy, and will be for some time yet" } });
    await allow.click();
    await expect(said).toContainText("It is unchanged and still waiting.");
    desk.posted = [];
    await press(page, main.getByRole("button", { name: "No", exact: true }), true);
    await nothingSent(page, "a press straight after a failed answer sent another");
    await settle(allow);
    const top = async () => (await allow.boundingBox()).y + await page.evaluate(() => scrollY), before = await top();
    await main.getByRole("button", { name: "Check again", exact: true }).click();
    await main.getByText("Checked just now. It is unchanged.").waitFor();
    // The line may wrap and push the choices down.
    if (Math.abs(await top() - before) > 4) {
      await press(page, allow, true);
      await nothingSent(page, "a press landed on choices that had just moved");
      await settle(allow);
    }
    desk.answer = undefined;
    await allow.click();
    await expect.poll(ids).toEqual(["a"]);
  });

  await rule("the sample's one-click answer holds wherever it shows", async open => {
    for (const path of ["/", "/hobs", "/hobs/hazel", "/bots/hazel", "/approvals/sample"]) {
      const { page, main, shows, settle } = await open({ still: true }), sent = [];
      put();
      await page.route(url => url.pathname.startsWith("/v1/hearth/jobs/"), route => { sent.push(path); return route.fulfill({ json: {} }); });
      await page.goto(origin + path);
      const approve = main.getByRole("button", { name: "Approve once", exact: true });
      await shows(approve);
      await press(page, approve);
      await page.clock.runFor(50);
      await pause(200);
      assert.deepEqual(sent, [], `a press on the sample just shown at ${path} answered it`);
      await settle(approve);
      await approve.click();
      await expect.poll(() => sent, `a later press at ${path} was not taken`).toEqual([path]);
    }
  });

  // A hob's question in chat holds in the same way.
  const question = async open => {
    const opened = await open({ still: true }), { page, shows } = opened;
    put();
    const now = new Date().toISOString(), asked = { answered: 0 };
    const turn = { id: "held", created_at: now, updated_at: now, state: "waiting", event: "needs_confirmation", message: "Read it", data: { promptId: "p1", reason: "Read the notebook?" } };
    await page.route(url => url.pathname === "/v1/chat-turns" && url.searchParams.get("bot") === "quill", route => route.fulfill({ json: { turn } }));
    await page.route(url => url.pathname === "/v1/chat-turns/held", route => route.fulfill({ json: turn }));
    await page.route(url => url.pathname.startsWith("/v1/prompts/"), route => { asked.answered++; return route.fulfill({ json: {} }); });
    await page.goto(`${origin}/bots/quill`);
    const approve = page.getByRole("button", { name: "Approve: Read the notebook?" });
    await shows(approve);
    return { ...opened, approve, asked };
  };

  await rule("a press on a chat question just shown is ignored", async open => {
    const { page, approve, asked, settle } = await question(open);
    await press(page, approve);
    await pause(200);
    assert.equal(asked.answered, 0, "a question was answered as it appeared");
    await settle(approve);
    await approve.click();
    await expect.poll(() => asked.answered).toBe(1);
  });

  await rule("Enter or a mouse button held on a chat question", async open => {
    const { page, approve, asked, shows, settle } = await question(open);
    await enterHeld(page, approve, settle);
    await pause(200);
    assert.equal(asked.answered, 0, "a held Enter answered the question");
    await page.reload();
    await shows(approve);
    await page.mouse.move(...await centre(approve));
    await page.mouse.down();
    await settle(approve);
    await page.mouse.up();
    await pause(200);
    assert.equal(asked.answered, 0, "a button let go after the hold answered the question");
    await approve.click();
    await expect.poll(() => asked.answered).toBe(1);
  });

  await rule("Enter held on the older console", async open => {
    const { page, shows, settle } = await open({ still: true, older: true });
    put(request("a"));
    await page.goto(`${origin}/approvals`);
    const once = page.getByRole("button", { name: "Approve once", exact: true });
    await shows(once);
    await enterHeld(page, once, settle);
    await nothingSent(page, "a held Enter answered on the older console");
    await page.keyboard.press("Enter");
    await expect.poll(ids).toEqual(["a"]);
  });

  assert.deepEqual(desk.failures, []);
});
