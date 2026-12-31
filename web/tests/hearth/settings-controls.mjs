// Settings controls: limits, time zones, focus, GitHub's place, forced colours and sizes.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { settingsChecks, sleep, tailKey, toolsKey } from "./helpers/settings.mjs";
import { workshop } from "./workshop.mjs";

await workshop(tools => settingsChecks(tools, async ({ check, prefs, post }) => {
  await check("forced colours show each switch and which way it is", async ({ page, toggle }) => {
    const look = name => toggle(name).evaluate(button => {
      const track = button.querySelector("span"), style = getComputedStyle(track);
      return { edge: style.borderTopStyle === "solid" && parseFloat(style.borderTopWidth) > 0, track: style.backgroundColor, knob: getComputedStyle(track, "::before").backgroundColor };
    });
    const on = await look("Delivery sound");
    await toggle("Delivery sound").click();
    await expect(toggle("Delivery sound")).not.toBeChecked();
    await page.mouse.move(0, 0);
    const off = await look("Delivery sound");
    for (const state of [on, off]) assert.ok(state.edge && state.track !== state.knob, JSON.stringify(state));
    assert.notEqual(on.track, off.track, "on and off look the same");
    const install = await page.getByRole("button", { name: "Install Hob" }).evaluate(el => parseFloat(getComputedStyle(el).borderTopWidth));
    assert.ok(install > 0, "Install Hob has no edge");
  }, { live: true, context: { forcedColors: "active" } });

  await check("another setting leaves an unsaved zone alone", async ({ page, toggle, zone }) => {
    await toggle("Delivery sound").click();
    await expect.poll(async () => (await prefs()).sound).toBe(false);
    assert.equal((await prefs()).timezone, "");
    await page.getByRole("button", { name: "Use this zone" }).waitFor();
    await zone.selectOption("Asia/Tokyo");
    await expect.poll(async () => (await prefs()).timezone).toBe("Asia/Tokyo");
    assert.equal(await page.getByRole("alert").filter({ hasText: /./ }).count(), 0);
  }, { saved: { timezone: "" } });

  await check("Use this zone hands focus to the list", async ({ page, zone }) => {
    await page.getByRole("button", { name: "Use this zone" }).focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("button", { name: "Use this zone" })).toHaveCount(0);
    await expect(zone).toBeFocused();
  }, { saved: { timezone: "" } });

  for (const [path, landing] of [["/settings/delivery", "How hard they work"], ["/settings/system", "Restart needed (config.toml)"]]) {
    await check(`Retry keeps focus on ${path}`, async ({ page, limits }) => {
      limits.down = true;
      await page.reload();
      const retry = page.getByRole("button", { name: "Retry", exact: true });
      await retry.focus();
      limits.down = false;
      await page.keyboard.press("Enter");
      await expect(retry).toHaveCount(0);
      await expect(page.getByRole("region", { name: landing })).toBeFocused();
    }, { live: true, path });
  }

  await check("in-between zones are never sent", async ({ zone, prefWrites }) => {
    const writes = await prefWrites();
    writes.delay = 400;
    for (const value of ["Africa/Accra", "Africa/Cairo", "Asia/Tokyo", "Europe/Paris"]) await zone.selectOption(value);
    await expect.poll(async () => (await prefs()).timezone, { timeout: 5000 }).toBe("Europe/Paris");
    assert.deepEqual(writes.sent.map(w => w.timezone), ["Africa/Accra", "Europe/Paris"]);
  });

  await check("a blank limit does not promise Unlimited", async ({ row, limits, page }) => {
    limits.rows[0].value = 25;
    await page.reload();
    const tools = row("Tool calls in one turn");
    await tools.getByRole("spinbutton").fill("");
    await expect(tools.getByRole("slider")).toHaveAttribute("aria-valuetext", "Not set");
    await expect(tools.getByRole("spinbutton")).not.toHaveAttribute("placeholder", "Unlimited");
  });

  await check("the top value can be chosen from Unlimited", async ({ row, page }) => {
    const tools = row("Tool calls in one turn"), slider = tools.getByRole("slider");
    await slider.scrollIntoViewIfNeeded();
    const box = await slider.boundingBox();
    await page.mouse.click(box.x + box.width - 1, box.y + box.height / 2);
    await expect(tools.getByRole("spinbutton")).toHaveValue("500");
  });

  await check("a wide slider holds still under a drag and reaches zero", async ({ row, page }) => {
    const recall = row("Memory space each turn, in tokens"), slider = recall.getByRole("slider"), number = recall.getByRole("spinbutton");
    await slider.scrollIntoViewIfNeeded();
    const box = await slider.boundingBox(), y = box.y + box.height / 2;
    await page.mouse.move(box.x + box.width / 2, y);
    await page.mouse.down();
    const seen = [];
    for (const x of [30, 31, 30, 31, 30, 31]) {
      await page.mouse.move(box.x + x, y);
      seen.push(`${x}:${await number.inputValue()}`);
    }
    await page.mouse.move(box.x, y);
    const floor = await number.inputValue();
    await page.mouse.up();
    assert.equal(new Set(seen).size, 2, `flickered: ${seen.join(" ")}`);
    assert.equal(floor, "0");
  });

  await check("an out-of-range limit is said plainly and tied to its field", async ({ row, limits }) => {
    const tools = row("Tool calls in one turn"), number = tools.getByRole("spinbutton");
    limits.refuse = 400;
    await number.fill("900");
    await number.press("Enter");
    await tools.getByRole("alert").filter({ hasText: /^Enter a whole number from 1 to 500\.$/ }).waitFor();
    await expect(number).toHaveAttribute("aria-invalid", "true");
    await expect(number).toHaveAccessibleDescription(/Enter a whole number from 1 to 500\./);
  });

  await check("two limits saved together are both kept", async ({ row, limits }) => {
    limits.delay = 800;
    const tools = row("Tool calls in one turn"), tail = row("Recent chat to reread, in tokens");
    await tools.getByRole("spinbutton").fill("40");
    await tail.getByRole("spinbutton").fill("5000");
    await tools.getByRole("button", { name: "Save" }).click();
    await tail.getByRole("button", { name: "Save" }).click();
    await tools.getByText("Saved. New turns will use it.").waitFor();
    await tail.getByText("Saved. New turns will use it.").waitFor();
    assert.deepEqual(limits.writes, [[toolsKey, 40], [tailKey, 5000]]);
  });

  await check("a saved value shows even when the re-read fails", async ({ row, limits }) => {
    limits.downAfterWrite = true;
    const tools = row("Tool calls in one turn"), number = tools.getByRole("spinbutton");
    await number.fill("40");
    await number.press("Enter");
    await tools.getByText("Saved. New turns will use it.").waitFor();
    await expect(number).toHaveValue("40");
  });

  await check("a limit refused after leaving is still reported", async ({ page, row, limits, away }) => {
    limits.delay = 1500;
    limits.refuse = 503;
    const number = row("Tool calls in one turn").getByRole("spinbutton");
    await number.fill("40");
    await number.press("Enter");
    await away();
    await page.getByText("Tool calls in one turn was not saved. The cluster is not ready.").waitFor();
  });

  await check("the page holds GitHub's place while it answers", async ({ page, toggle }) => {
    await page.route("**/v1/github", async route => { await sleep(1500); await route.fulfill({ json: { connected: false, pending: false } }).catch(() => {}); });
    await page.reload();
    const below = toggle("Show tool activity in chat");
    await page.getByRole("region", { name: "Latest in Files" }).waitFor();
    await sleep(300);
    const before = await below.boundingBox();
    await page.getByText("Not connected", { exact: true }).waitFor();
    assert.deepEqual(await below.boundingBox(), before);
  }, { live: true });

  await check("wide screens show two columns", async ({ page }) => {
    for (const width of [1440, 1920]) {
      await page.setViewportSize({ width, height: 950 });
      const columns = await page.locator(".hb-columns").evaluate(el => getComputedStyle(el).gridTemplateColumns.split(" ").length);
      assert.equal(columns, 2, `${columns} columns at ${width}`);
    }
  });

  await check("phone links are big enough to tap", async ({ page }) => {
    for (const link of [page.getByRole("link", { name: /^System settings/ }), page.getByRole("region", { name: "Latest in Files" }).locator(".hb-setting-label a").first()]) {
      const box = await link.boundingBox();
      assert.ok(box.height >= 44, `${await link.textContent()} is ${box.height}px`);
    }
  }, { context: { viewport: { width: 390, height: 844 }, hasTouch: true } });

  await check("a slow GitHub answer does not hold the page", async ({ page }) => {
    await page.route("**/v1/github", async route => {
      if (route.request().method() === "POST") await sleep(5000);
      await route.fulfill({ json: { connected: false, pending: false } }).catch(() => {});
    });
    await page.reload();
    await page.getByRole("button", { name: "Connect GitHub" }).click();
    await page.getByRole("link", { name: /^System settings/ }).click();
    await page.getByRole("heading", { name: "System settings", level: 1 }).waitFor({ timeout: 2000 });
  }, { live: true });

  await check("a limit that gets no answer does not hold the settings pages", async ({ page, row, away }) => {
    await page.route(url => url.pathname.startsWith("/v1/settings/"), () => {});
    const number = row("Tool calls in one turn").getByRole("spinbutton");
    await number.fill("40");
    await number.press("Enter");
    await away();
    await page.getByRole("region", { name: "Restart needed (config.toml)" }).waitFor({ timeout: 4000 });
  }, { live: true });

  await check("a zone saved in another tab hands focus to the list", async ({ page, zone }) => {
    await page.getByRole("button", { name: "Use this zone" }).focus();
    await post("/v1/hearth/preferences", { timezone: "Asia/Tokyo" });
    await expect(page.getByRole("button", { name: "Use this zone" })).toHaveCount(0);
    await expect(zone).toBeFocused();
  }, { saved: { timezone: "" } });

  await check("the page holds still where GitHub is not set up", async ({ page, toggle }) => {
    await page.route("**/v1/github", async route => { await sleep(1000); await route.fulfill({ status: 404, json: { error: "not found" } }).catch(() => {}); });
    await page.reload();
    await page.getByText("Checking your connection…").waitFor();
    const before = await toggle("Show tool activity in chat").boundingBox();
    await page.getByText("GitHub is not set up on this node.").waitFor();
    assert.deepEqual(await toggle("Show tool activity in chat").boundingBox(), before);
  }, { live: true });

  await check("a limit whose answer is lost is still saved", async ({ page, row, limits }) => {
    await page.route(url => url.pathname.startsWith("/v1/settings/"), async route => {
      const { value } = route.request().postDataJSON();
      limits.rows = limits.rows.map(r => r.key === toolsKey ? { ...r, value, source: "stored" } : r);
      await route.abort();
    });
    const tools = row("Tool calls in one turn"), number = tools.getByRole("spinbutton");
    await number.fill("40");
    await number.press("Enter");
    await tools.getByText("Saved. New turns will use it.").waitFor();
    await expect(number).toHaveValue("40");
  });
}));
