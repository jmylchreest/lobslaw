// The keyboard: focus stays in sight on phones, and moves on when a page or message goes.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { request, requestDesk } from "./helpers/requests.mjs";
import { steps, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  const { step, done } = steps(browser);
  const open = async (path, options = {}) => {
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    page.setDefaultTimeout(8000);
    await page.goto(origin + path);
    await heading(page).waitFor();
    return page;
  };
  const heading = (page, name) => page.getByRole("main").getByRole("heading", { level: 1, ...(name && { name, exact: true }) });
  const phone = { viewport: { width: 390, height: 844 } };
  const follow = async (page, link) => { await link.focus(); await page.keyboard.press("Enter"); };

  // Tabs through the page and lists each control wholly behind the bar at the bottom.
  const covered = async (page, key) => {
    const hidden = [];
    let seen = 0;
    for (; seen < 60; seen++) {
      await page.keyboard.press(key);
      const found = await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => {
        const el = document.activeElement, bar = document.querySelector(".hb-tabbar"), box = el.getBoundingClientRect();
        if (el === document.body) return resolve(null);
        resolve(!bar.contains(el) && (box.top >= bar.getBoundingClientRect().top || box.bottom <= 0) ? el.textContent.trim().slice(0, 30) || el.id : "");
      }))));
      if (found === null) break;
      if (found) hidden.push(found);
    }
    assert.ok(seen > 8, `only ${seen} controls were reached`);
    return hidden;
  };

  await step("nothing focused on a phone is behind the bottom bar", async () => {
    const hidden = {};
    const page = await open("/", phone);
    for (const path of ["/", "/hobs", "/hobs/fern", "/settings/delivery", "/schedules/monitor", "/artifacts/support-report"]) {
      await page.goto(origin + path);
      await heading(page).waitFor();
      await page.waitForLoadState("networkidle").catch(() => {});
      for (const key of ["Tab", "Shift+Tab"]) hidden[`${path} ${key}`] = await covered(page, key);
    }
    const desk = requestDesk(browser);
    desk.put(request("first"), request("second"));
    const { page: review, allow } = await desk.open(phone);
    await review.goto(origin + "/approvals/first");
    await allow.waitFor();
    for (const key of ["Tab", "Shift+Tab"]) hidden[`request ${key}`] = await covered(review, key);
    assert.deepEqual(Object.fromEntries(Object.entries(hidden).filter(([, names]) => names.length)), {});
  });

  await step("a followed link starts at the new page's heading", async () => {
    const page = await open("/hobs");
    await follow(page, page.getByRole("main").locator('a[href="/hobs/fern"]').first());
    await expect(heading(page, "Fern")).toBeFocused();
    await follow(page, page.getByRole("main").getByRole("link", { name: "Watch for a change", exact: true }));
    await expect(heading(page, "Watch for a change")).toBeFocused();
    await page.goBack();
    await expect(heading(page, "Fern")).toBeFocused();
  });

  await step("a page opened from further down starts at its top, and Back returns", async () => {
    for (const [width, scroller] of [[1440, () => document.documentElement], [390, () => document.getElementById("root")]]) {
      const page = await open("/hobs", { viewport: { width, height: 700 } });
      const down = () => page.evaluate(`(${scroller})().scrollTop`);
      const link = page.getByRole("main").locator('a[href="/hobs/pip"]').first();
      await link.focus();
      await page.evaluate(`(${scroller})().scrollTo(0, 400)`);
      await expect.poll(down).toBe(400);
      await page.keyboard.press("Enter");
      await expect(heading(page, "Pip")).toBeFocused();
      await expect(heading(page, "Pip")).toBeInViewport({ ratio: 1 });
      assert.equal(await down(), 0, `opened part way down at ${width}px`);
      await page.goBack();
      await link.waitFor();
      await expect.poll(down, "Back lost its place").toBe(400);
    }
  });

  await step("a phone returns to its place with focus on something both pages share", async () => {
    const page = await open("/hobs", { viewport: { width: 390, height: 700 } });
    await page.route("**/v1/hearth", async route => {
      const response = await route.fetch(), state = await response.json();
      await route.fulfill({ response, json: { ...state, prefs: { ...state.prefs, checksPaused: true } } });
    });
    await page.reload();
    const shared = { link: page.getByRole("link", { name: /^Resume on Schedules/ }), main: page.locator("#hearth-main") };
    const pane = page.locator("#root"), pip = page.getByRole("main").locator('a[href="/hobs/pip"]').first();
    for (const [name, control] of Object.entries(shared)) {
      await shared.link.waitFor();
      await pip.focus();
      await pane.evaluate(el => el.scrollTo(0, 400));
      await page.keyboard.press("Enter");
      await expect(heading(page, "Pip")).toBeFocused();
      await control.focus();
      await page.goBack();
      await pip.waitFor();
      await expect.poll(() => pane.evaluate(el => el.scrollTop), `lost its place with focus on the ${name}`).toBe(400);
      await expect(control).toBeFocused();
    }
  });

  await step("a question waiting in chat is focused before the heading", async () => {
    const page = await open("/hobs"), now = new Date().toISOString();
    const turn = { id: "held", created_at: now, updated_at: now, state: "waiting", event: "needs_confirmation", message: "Read it", data: { promptId: "p1", reason: "Read the notebook?" } };
    await page.route(url => url.pathname === "/v1/chat-turns" && url.searchParams.get("bot") === "fern", route => route.fulfill({ json: { turn } }));
    await page.route("**/v1/chat-turns/held", route => route.fulfill({ json: turn }));
    await follow(page, page.getByRole("main").locator('a[href="/bots/fern"]').first());
    await page.getByRole("button", { name: /^Approve: Read the notebook/ }).waitFor();
    await expect(page.locator(".ask")).toBeFocused();
  });

  await step("search and Start now lead to the new page's heading", async () => {
    const page = await open("/");
    await page.keyboard.press("Control+k");
    await page.getByRole("combobox").fill("Files");
    await expect(page.getByRole("option", { name: /^Files/ }).first()).toHaveAttribute("aria-selected", "true");
    await page.keyboard.press("Enter");
    await expect(heading(page, "Files")).toBeFocused();
    await page.goto(origin + "/jobs/new");
    await page.getByRole("textbox", { name: "What needs doing?" }).fill("Compare oak prices");
    await follow(page, page.getByRole("button", { name: "Start now", exact: true }));
    await page.waitForURL(/\/(jobs|threads)\/(?!new)/);
    await expect(heading(page, "Compare oak prices")).toBeFocused();
  });

  await step("a page that loads late is still started at its heading, unless the person moved on", async () => {
    for (const moved of [false, true]) {
      const page = await open("/hobs");
      const link = page.getByRole("main").locator('a[href="/bots/fern"]').first();
      // Stands in for a page whose heading comes once it has loaded.
      await page.evaluate(() => {
        const main = document.getElementById("hearth-main");
        new MutationObserver((_, watch) => {
          const title = main.querySelector("h1");
          if (location.pathname !== "/bots/fern" || !title) return;
          watch.disconnect();
          const spot = document.createComment("");
          title.replaceWith(spot);
          window.arrive = () => spot.replaceWith(title);
        }).observe(main, { childList: true, subtree: true });
      });
      await follow(page, link);
      await page.waitForFunction(() => window.arrive);
      if (moved) await page.keyboard.press("Tab");
      await page.evaluate(() => window.arrive());
      if (moved) await expect(heading(page, "Fern")).not.toBeFocused();
      else await expect(heading(page, "Fern")).toBeFocused();
      await page.close();
    }
  });

  await step("focus is left alone when the page did not take it", async () => {
    const page = await open("/");
    assert.equal(await page.evaluate(() => document.activeElement === document.body), true, "the first page took the focus");
    const tab = page.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: /^Jobs/ });
    await follow(page, tab);
    await heading(page, "Jobs").waitFor();
    await expect(tab).toBeFocused();
    const time = page.getByRole("combobox", { name: "Time", exact: true });
    await time.focus();
    await time.selectOption({ index: await time.evaluate(el => el.selectedIndex === 1 ? 2 : 1) });
    await expect(page).toHaveURL(/\?/);
    await expect(time).toBeFocused();
    await follow(page, page.getByRole("main").getByRole("button", { name: "New job", exact: true }));
    await expect(page.getByRole("textbox", { name: "What needs doing?" })).toBeFocused();
  });

  await step("dismissing a message moves on to the heading", async () => {
    const page = await open("/hobs/fern");
    await page.getByRole("main").getByRole("textbox").first().fill("Likes short notes.");
    await page.getByRole("button", { name: "Save notes", exact: true }).click();
    const dismiss = page.getByRole("button", { name: "Dismiss message", exact: true });
    await follow(page, dismiss);
    await expect(dismiss).toHaveCount(0);
    await expect(heading(page, "Fern")).toBeFocused();
  });

  await step("a form still sending does not hold back the next page", async () => {
    const page = await open("/artifacts/support-report");
    let reply;
    const held = new Promise(resolve => { reply = resolve; });
    await page.route("**/v1/hearth/artifacts/support-report", async route => {
      if (route.request().method() !== "POST") return route.fallback();
      await held;
      await route.abort();
    });
    await page.getByLabel("What would you like changed or reviewed?").fill("Shorter, please.");
    const asked = page.waitForRequest(sent => sent.method() === "POST" && sent.url().endsWith("/artifacts/support-report"));
    await page.getByRole("button", { name: "Ask for changes", exact: true }).last().click();
    await asked;
    await page.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: /^Home/ }).click();
    await expect(heading(page, "What people keep asking us")).toHaveCount(0);
    reply();
  });

  done();
});
