// The painted lane: rings that show against it, a picture that opens in place, and no sliding when still.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { steps, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  const { step, done } = steps(browser);
  const still = () => localStorage.setItem("hob-scenery-motion", "off");
  const open = async (path, { init, at, ...options } = {}) => {
    const context = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    const page = await context.newPage();
    page.setDefaultTimeout(8000);
    if (at) await page.clock.setFixedTime(at);
    if (init) await page.addInitScript(init);
    await page.goto(origin + path);
    await page.getByRole("main").getByRole("heading", { level: 1 }).waitFor();
    return page;
  };

  // Reads the drawn ring above a control's middle, and what is drawn on each side of it.
  const ringContrast = async (page, control) => {
    await page.keyboard.press("Tab");
    await control.focus();
    await control.evaluate(el => {
      el.scrollIntoView({ block: "center" });
      return Promise.all(el.getAnimations().map(each => each.finished));
    });
    const { ring, across, x, y } = await control.evaluate(el => {
      const style = getComputedStyle(el), box = el.getBoundingClientRect();
      return { ring: style.outlineColor, across: parseFloat(style.outlineWidth), x: Math.round(box.x + box.width / 2), y: Math.round(box.y) };
    });
    const shot = (await page.screenshot({ clip: { x, y: y - 12, width: 1, height: 14 } })).toString("base64");
    return page.evaluate(async ({ shot, ring, across }) => {
      const picture = await createImageBitmap(new Blob([Uint8Array.from(atob(shot), byte => byte.charCodeAt(0))]));
      const canvas = new OffscreenCanvas(1, picture.height).getContext("2d");
      canvas.drawImage(picture, 0, 0);
      const column = Array.from({ length: picture.height }, (_, at) => [...canvas.getImageData(0, at, 1, 1).data].slice(0, 3));
      const light = colour => colour.map(v => v / 255).map(v => v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4).reduce((sum, v, i) => sum + v * [.2126, .7152, .0722][i], 0);
      const contrast = (a, b) => (Math.max(light(a), light(b)) + .05) / (Math.min(light(a), light(b)) + .05);
      const wanted = ring.match(/\d+/g).slice(0, 3).map(Number);
      const drawn = column.flatMap((colour, at) => colour.every((v, i) => Math.abs(v - wanted[i]) < 4) ? [at] : []);
      if (drawn.length < across) return 0;
      return Math.min(contrast(wanted, column[drawn[0] - 1]), contrast(wanted, column[drawn.at(-1) + 1]));
    }, { shot, ring, across });
  };

  await step("the focus ring shows against the scenery at every hour", async () => {
    const faint = [];
    for (const width of [1440, 390]) for (const colorScheme of ["light", "dark"]) {
      const page = await open("/", { init: still, colorScheme, at: new Date("2026-12-30T12:30:00Z"), viewport: { width, height: 844 } });
      for (const [path, role, name] of [["/", "button", "Catch me up"], ["/hobs/fern", "link", "Watch for a change"], ["/schedules/monitor", "link", "A job"], ["/bots/new", "button", /^Researcher/], ["/bots/new", "button", /^Your own hob/]]) {
        for (const time of ["23:30", "06:10", "12:30", "17:50"]) {
          await page.clock.setFixedTime(new Date(`2026-12-30T${time}:00Z`));
          await page.goto(origin + path);
          const control = page.getByRole("main").getByRole(role, { name, exact: true }).first();
          await control.waitFor();
          const contrast = await ringContrast(page, control);
          if (contrast < 3) faint.push(`${name} at ${time}, ${colorScheme}, ${width}px: ${contrast.toFixed(2)}`);
        }
      }
      await page.context().close();
    }
    assert.deepEqual(faint, [], faint.join("; "));
  });

  await step("forced colours still show the ring", async () => {
    const page = await open("/", { forcedColors: "active" });
    const button = page.getByRole("button", { name: "Catch me up", exact: true });
    await page.keyboard.press("Tab");
    await button.focus();
    assert.deepEqual(await button.evaluate(el => [getComputedStyle(el).outlineStyle, getComputedStyle(el).outlineWidth]), ["solid", "2px"]);
  });

  const watch = () => {
    window.shifted = 0;
    new PerformanceObserver(list => { for (const each of list.getEntries()) if (!each.hadRecentInput) window.shifted += each.value; }).observe({ type: "layout-shift", buffered: true });
  };
  await step("pages open with the picture already in place", async () => {
    const moved = [];
    for (const [width, height] of [[1440, 950], [390, 844]]) {
      const page = await open("/", { init: watch, viewport: { width, height } });
      for (const path of ["/", "/hobs", "/hobs/fern", "/jobs/pricing-scan", "/bots/new", "/schedules/monitor", "/learned", "/jobs", "/jobs/new", "/artifacts/support-report", "/settings/delivery", "/bots/fern"]) {
        await page.goto(origin + path);
        await page.getByRole("main").getByRole("heading", { level: 1 }).waitFor();
        await page.waitForTimeout(500);
        const shift = await page.evaluate(() => window.shifted);
        // A web font arriving late moves text by about .02.
        if (shift >= .04) moved.push(`${path} at ${width}px: ${shift.toFixed(3)}`);
      }
      await page.context().close();
    }
    assert.deepEqual(moved, [], moved.join("; "));
  });

  // Holds one answer back, for ever if no time is given, and says whether it was asked for.
  const hold = async (page, late, wait) => {
    let asked = false;
    await page.route(url => url.pathname === `/v1/${late}`, async route => {
      asked = true;
      if (!wait) return;
      await page.waitForTimeout(wait);
      await route.continue();
    });
    return () => asked;
  };
  await step("late answers don't move the page", async () => {
    const moved = await Promise.all([["/hobs", 390, "bots"], ["/hobs/fern", 1440, "bots"], ["/bots/new", 1440, "groups"], ["/jobs/new", 390, "session"], ["/", 390, "task-approvals"]].map(async ([path, width, late]) => {
      const page = await open("/", { init: watch, viewport: { width, height: 844 } });
      const asked = await hold(page, late, 400);
      await page.goto(origin + path);
      await page.getByRole("main").getByRole("heading", { level: 1 }).waitFor();
      await page.waitForTimeout(700);
      assert.ok(asked(), `${path} never asked for ${late}`);
      return { path, late, shift: await page.evaluate(() => window.shifted) };
    }));
    assert.deepEqual(moved.filter(({ shift }) => shift >= .04), []);
  });

  await step("an answer that never comes holds nothing up", async () => {
    await Promise.all(["bots", "task-approvals"].map(async late => {
      const page = await open("/");
      const asked = await hold(page, late);
      await page.goto(origin + "/");
      await page.getByRole("main").getByRole("heading", { level: 1 }).waitFor({ timeout: 4000 });
      assert.ok(asked(), `Home never asked for ${late}`);
    }));
  });

  await step("leaving Home never throws the picture away", async () => {
    const page = await open("/");
    await page.evaluate(() => {
      window.lifts = [];
      const { style } = document.documentElement;
      new MutationObserver(() => window.lifts.push(parseFloat(style.getPropertyValue("--scene-lift")) || 0)).observe(document.documentElement, { attributeFilter: ["style"] });
    });
    const before = await page.evaluate(() => parseFloat(document.documentElement.style.getPropertyValue("--scene-lift")));
    await page.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: /^Jobs/ }).click();
    await page.getByRole("main").getByRole("heading", { level: 1, name: "Jobs", exact: true }).waitFor();
    await page.waitForTimeout(300);
    const lifts = await page.evaluate(() => window.lifts);
    assert.ok(lifts.every(lift => lift >= 0 && lift <= before), `the picture went from ${before} to ${lifts}`);
  });

  await step("nothing slides or fades once the house is still", async () => {
    const page = await open("/", { init: still, viewport: { width: 390, height: 844 } });
    const running = () => page.evaluate(() => document.getAnimations().filter(each => each.effect.getComputedTiming().duration > 1).map(each => each.animationName ?? each.transitionProperty));
    await page.getByRole("button", { name: "More", exact: true }).click();
    assert.deepEqual(await running(), [], "More slides in");
    await page.keyboard.press("Escape");
    await page.keyboard.press("Control+k");
    await page.getByRole("combobox").waitFor();
    assert.deepEqual(await running(), [], "search slides in");
    await page.goto(origin + "/bots/bracken");
    await page.locator(".opening").waitFor();
    assert.deepEqual((await running()).filter(name => name !== "spin"), [], "the chat greeting slides in");
    await page.locator(".feedback-region").evaluate(el => { el.innerHTML = '<div class="action-feedback"><svg class="success-check"></svg></div>'; });
    assert.deepEqual((await running()).filter(name => name !== "spin"), [], "a confirmation slides in");
  });

  await step("loading still shows once the house is still", async () => {
    const page = await open("/", { init: still });
    await page.evaluate(() => document.querySelector(".hb").insertAdjacentHTML("beforeend", '<i class="hb-spinner"></i>'));
    await expect(page.locator(".hb-spinner")).toHaveCSS("animation-name", "hb-spin");
  });

  done();
});
