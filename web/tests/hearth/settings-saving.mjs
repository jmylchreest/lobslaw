// Saving preferences: slow, refused and lost answers, and other people's changes.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { settingsChecks, sleep } from "./helpers/settings.mjs";
import { workshop } from "./workshop.mjs";

await workshop(tools => settingsChecks(tools, async ({ check, prefs, usual, post }) => {
  await check("leaving mid-save and returning keeps both changes", async ({ toggle, prefWrites, away, back }) => {
    const writes = await prefWrites();
    writes.delay = 1500;
    await toggle("Delivery sound").click();
    await away();
    await back();
    await expect(toggle("Delivery sound")).not.toBeChecked({ timeout: 500 });
    writes.delay = 0;
    await toggle("Quiet hours").click();
    await expect.poll(async () => (await prefs()).quietStart).toBe("");
    await sleep(2500);
    const saved = await prefs();
    assert.deepEqual([saved.sound, saved.quietStart], [false, ""]);
  });

  await check("a slow refresh after a save flips nothing back", async ({ page, toggle }) => {
    let slow;
    const held = new Promise(started => {
      void page.route(url => url.pathname === "/v1/hearth", async route => {
        if (slow) return route.continue();
        slow = true;
        const response = await route.fetch();
        started();
        await sleep(2000);
        await route.fulfill({ response }).catch(() => {});
      });
    });
    await held;
    await toggle("Delivery sound").click();
    const seen = [];
    for (let i = 0; i < 25; i++) { await sleep(100); seen.push(await toggle("Delivery sound").getAttribute("aria-checked")); }
    assert.ok(!seen.includes("true"), `flipped back: ${seen.join(",")}`);
  });

  await check("a refused save while retyping keeps the newer time", async ({ from, alert, prefWrites }) => {
    const writes = await prefWrites();
    writes.delay = 800;
    writes.refuse = 1;
    await from.fill("23:00");
    await from.press("Enter");
    await from.fill("23:30");
    await alert("The node is busy").waitFor();
    await from.press("Enter");
    await expect.poll(async () => (await prefs()).quietStart, { timeout: 5000 }).toBe("23:30");
    await expect(from).toHaveValue("23:30");
  });

  await check("refused quiet hours hand focus back to the switch", async ({ page, toggle, from, prefWrites }) => {
    const writes = await prefWrites();
    writes.delay = 700;
    writes.refuse = 1;
    await toggle("Quiet hours").focus();
    await page.keyboard.press("Space");
    await from.focus();
    await expect(from).toHaveCount(0);
    await expect(toggle("Quiet hours")).toBeFocused();
  }, { saved: { quietStart: "", quietEnd: "" } });

  await check("quiet hours move to any range, and both can be cleared", async ({ page, toggle, from, until, alert }) => {
    await from.fill("07:00");
    await until.focus();
    await alert("Not saved yet. Start and end must be different.").waitFor();
    await expect(from).toHaveValue("07:00");
    await until.fill("22:00");
    await until.press("Enter");
    await expect.poll(async () => [(await prefs()).quietStart, (await prefs()).quietEnd].join()).toBe("07:00,22:00");
    await from.fill("");
    await until.focus();
    await alert("Choose a start time too.").waitFor();
    await until.fill("");
    await until.press("Enter");
    await expect.poll(async () => (await prefs()).quietStart).toBe("");
    await expect(from).toHaveCount(0);
    await expect(toggle("Quiet hours")).toBeFocused();
  });

  await check("a typed time is saved on Back", async ({ page, from, away, back }) => {
    await away();
    await back();
    await from.focus();
    await from.fill("21:00");
    await page.goBack();
    await page.getByRole("heading", { name: "System settings", level: 1 }).waitFor();
    await expect.poll(async () => (await prefs()).quietStart).toBe("21:00");
  });

  // Long waits are cut short, so a request with no answer is given up soon.
  const hasty = page => page.addInitScript(() => {
    const real = AbortSignal.timeout.bind(AbortSignal);
    AbortSignal.timeout = ms => real(Math.min(ms, 1500));
  });

  await check("a save that gets no answer does not hold up the next", async ({ page, toggle, alert }) => {
    await hasty(page);
    let first = true;
    await page.route("**/v1/hearth/preferences", async route => {
      if (!first) return route.continue();
      first = false;
    });
    await page.reload();
    await toggle("Delivery sound").click();
    await toggle("Quiet hours").click();
    await page.getByRole("status").filter({ hasText: "Saving…" }).first().waitFor();
    await alert("This may not be saved. Could not reach this node.").waitFor();
    await expect(toggle("Delivery sound")).toBeChecked();
    await expect.poll(async () => (await prefs()).quietStart).toBe("");
    assert.equal((await prefs()).sound, true);
  });

  await check("signing out waits for a save on its way", async ({ page, toggle, prefWrites }) => {
    const writes = await prefWrites();
    writes.delay = 700;
    let out = false;
    await page.route("**/v1/session", async route => {
      if (route.request().method() !== "DELETE") return route.continue();
      out = (await prefs()).quietStart === "";
      await route.fulfill({ json: { status: "ok" } });
    });
    await toggle("Delivery sound").click();
    await toggle("Quiet hours").click();
    const reloaded = page.waitForEvent("load");
    await page.getByRole("button", { name: "Sign out", exact: true }).click();
    await reloaded;
    assert.ok(out, "signed out before the changes were saved");
    assert.equal((await prefs()).sound, false);
  }, { live: true });

  await check("one quiet time leaves the other as someone else set it", async ({ page, from }) => {
    await page.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch(), body = await response.json();
      // This tab has not seen the new end time yet.
      await route.fulfill({ response, json: page.fresh ? body : { ...body, prefs: { ...body.prefs, quietEnd: "07:00" } } }).catch(() => {});
    });
    await page.reload();
    await from.waitFor();
    await post("/v1/hearth/settings", { ...usual, quietEnd: "08:00" });
    page.fresh = true;
    await from.fill("23:00");
    await from.press("Enter");
    await expect.poll(async () => (await prefs()).quietStart).toBe("23:00");
    assert.equal((await prefs()).quietEnd, "08:00");
  });

  await check("a held quiet time is tied to its fields, and goes with them", async ({ from, until, alert }) => {
    await from.fill("07:00");
    await until.focus();
    await alert("Start and end must be different.").waitFor();
    for (const field of [from, until]) {
      await expect(field).toHaveAttribute("aria-invalid", "true");
      await expect(field).toHaveAccessibleDescription(/Start and end must be different\./);
    }
    await post("/v1/hearth/settings", { ...usual, quietStart: "", quietEnd: "" });
    await expect(from).toHaveCount(0);
    await expect(alert("Start and end must be different.")).toHaveCount(0);
  });

  await check("a change made elsewhere mid-save is kept", async ({ toggle, prefWrites }) => {
    const writes = await prefWrites();
    writes.delay = 1200;
    await toggle("Delivery sound").click();
    await expect.poll(() => writes.sent.length).toBe(1);
    await post("/v1/hearth/preferences", { timezone: "Asia/Tokyo" });
    await expect.poll(async () => (await prefs()).sound).toBe(false);
    assert.equal((await prefs()).timezone, "Asia/Tokyo");
  });

  await check("a node on an older version is told nothing and loses nothing", async ({ page, toggle, alert }) => {
    const whole = [];
    page.on("request", request => { if (request.method() === "POST" && request.url().endsWith("/v1/hearth/settings")) whole.push(request.postDataJSON()); });
    await page.route("**/v1/hearth/preferences", route => route.fulfill({ status: 404, json: { error: "not found" } }));
    await toggle("Delivery sound").click();
    await expect(alert("different versions. Reload the page")).toBeVisible();
    await expect(toggle("Delivery sound")).toBeChecked();
    assert.deepEqual(whole, []);
    assert.deepEqual(await prefs(), usual);
  });
}));
