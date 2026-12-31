// Settings under strain: slow and refused saves, leaving mid-save, focus, forced colours and sizes.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

const toolsKey = "compute.limits.max_tool_calls_per_turn", tailKey = "compute.context.tail_tokens", recallKey = "compute.max_recall_tokens";
const sleep = ms => new Promise(done => setTimeout(done, ms));

// The sample node has no cluster settings, so they are answered here.
function node() {
  const state = { revision: 7, writes: [], delay: 0, refuse: 0, down: false, downAfterWrite: false };
  state.rows = [
    { key: toolsKey, value: 0, min: 1, max: 500, zero_means: "unlimited" },
    { key: tailKey, value: 4000, min: 1, max: 1_000_000 },
    { key: recallKey, value: 700, min: 0, max: 1_000_000 },
  ].map(row => ({ tier: 1, kind: "int", set: true, source: "file", default: row.value, file_value: row.value, can_write: true, ...row }));
  state.handle = async route => {
    const request = route.request(), url = new URL(request.url());
    if (url.pathname === "/v1/settings") {
      if (state.down) return route.fulfill({ status: 503, json: { error: "settings: the cluster is not ready, retry" } });
      return route.fulfill({ json: { revision: state.revision, can_write: true, settings: state.rows } });
    }
    const key = decodeURIComponent(url.pathname.slice("/v1/settings/".length));
    const body = request.method() === "PUT" ? request.postDataJSON() : {};
    await sleep(state.delay);
    if (state.refuse) return route.fulfill({ status: state.refuse, json: { error: "settings: the cluster is not ready, retry" } }).catch(() => {});
    if (body.revision !== undefined && body.revision !== state.revision) return route.fulfill({ status: 409, json: { error: "settings changed" } });
    state.revision++;
    state.writes.push([key, body.value]);
    state.rows = state.rows.map(row => row.key === key ? { ...row, value: body.value ?? row.file_value, source: body.value === undefined ? "file" : "stored" } : row);
    if (state.downAfterWrite) state.down = true;
    return route.fulfill({ json: {} }).catch(() => {});
  };
  return state;
}

await workshop(async ({ browser, origin, post, snapshot }) => {
  const failures = [];
  const prefs = async () => (await snapshot()).prefs;
  const usual = { timezone: "Europe/London", sound: true, quietStart: "22:00", quietEnd: "07:00", checksPaused: false };

  async function check(name, run, { saved = {}, live = false, context: options = {}, path = "/settings/delivery" } = {}) {
    await post("/v1/hearth/settings", { ...usual, ...saved });
    const context = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    const page = await context.newPage();
    page.setDefaultTimeout(6000);
    const limits = node();
    await page.route(url => url.pathname === "/v1/settings" || url.pathname.startsWith("/v1/settings/"), limits.handle);
    if (live) await page.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), demo: false } }).catch(() => {});
    });
    const tools = {
      page, context, limits,
      toggle: label => page.getByRole("switch", { name: label, exact: true }),
      zone: page.getByRole("combobox", { name: "Time zone", exact: true }),
      from: page.getByLabel("Quiet from", { exact: true }),
      until: page.getByLabel("Quiet until", { exact: true }),
      row: label => page.getByRole("form", { name: label }),
      alert: text => page.getByRole("alert").filter({ hasText: text }),
      // Slows or refuses preference writes without stopping them reaching the workshop.
      async prefWrites() {
        const writes = { delay: 0, refuse: 0, sent: [] };
        await page.route("**/v1/hearth/preferences", async route => {
          const refuse = writes.refuse;
          writes.refuse = 0;
          writes.sent.push(route.request().postDataJSON());
          await sleep(writes.delay);
          if (refuse) return route.fulfill({ status: 500, json: { error: "the node is busy" } }).catch(() => {});
          await route.continue().catch(() => {});
        });
        return writes;
      },
      async away() {
        await page.getByRole("link", { name: /^System settings/ }).click();
        await page.getByRole("heading", { name: "System settings", level: 1 }).waitFor();
      },
      back: () => page.getByRole("link", { name: "Back to Settings" }).click(),
    };
    try {
      await page.goto(origin + path);
      await page.getByRole("heading", { level: 1 }).waitFor();
      await run(tools);
      console.log(`ok    ${name}`);
    } catch (error) {
      failures.push(name);
      console.log(`FAIL  ${name}: ${error.message.split("\n").slice(0, 3).join(" | ")}`);
    }
    await context.close();
  }

  await check("1 forced colours show each switch and which way it is", async ({ page, toggle }) => {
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

  await check("2 leaving mid-save and returning keeps both changes", async ({ toggle, prefWrites, away, back }) => {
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

  await check("3a another setting leaves an unsaved zone alone", async ({ page, toggle, zone }) => {
    await toggle("Delivery sound").click();
    await expect.poll(async () => (await prefs()).sound).toBe(false);
    assert.equal((await prefs()).timezone, "");
    await page.getByRole("button", { name: "Use this zone" }).waitFor();
    await zone.selectOption("Asia/Tokyo");
    await expect.poll(async () => (await prefs()).timezone).toBe("Asia/Tokyo");
    assert.equal(await page.getByRole("alert").filter({ hasText: /./ }).count(), 0);
  }, { saved: { timezone: "" } });

  await check("3b a slow refresh after a save flips nothing back", async ({ page, toggle }) => {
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

  await check("3c a refused save while retyping keeps the newer time", async ({ from, alert, prefWrites }) => {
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

  await check("4a Use this zone hands focus to the list", async ({ page, zone }) => {
    await page.getByRole("button", { name: "Use this zone" }).focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("button", { name: "Use this zone" })).toHaveCount(0);
    await expect(zone).toBeFocused();
  }, { saved: { timezone: "" } });

  await check("4b refused quiet hours hand focus back to the switch", async ({ page, toggle, from, prefWrites }) => {
    const writes = await prefWrites();
    writes.delay = 700;
    writes.refuse = 1;
    await toggle("Quiet hours").focus();
    await page.keyboard.press("Space");
    await from.focus();
    await expect(from).toHaveCount(0);
    await expect(toggle("Quiet hours")).toBeFocused();
  }, { saved: { quietStart: "", quietEnd: "" } });

  for (const [path, landing] of [["/settings/delivery", "How hard they work"], ["/settings/system", "Restart needed (config.toml)"]]) {
    await check(`5 Retry keeps focus on ${path}`, async ({ page, limits }) => {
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

  await check("6 quiet hours move to any range, and both can be cleared", async ({ page, toggle, from, until, alert }) => {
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

  await check("7 in-between zones are never sent", async ({ zone, prefWrites }) => {
    const writes = await prefWrites();
    writes.delay = 400;
    for (const value of ["Africa/Accra", "Africa/Cairo", "Asia/Tokyo", "Europe/Paris"]) await zone.selectOption(value);
    await expect.poll(async () => (await prefs()).timezone, { timeout: 5000 }).toBe("Europe/Paris");
    assert.deepEqual(writes.sent.map(w => w.timezone), ["Africa/Accra", "Europe/Paris"]);
  });

  await check("8 a blank limit does not promise Unlimited", async ({ row, limits, page }) => {
    limits.rows[0].value = 25;
    await page.reload();
    const tools = row("Tool calls in one turn");
    await tools.getByRole("spinbutton").fill("");
    await expect(tools.getByRole("slider")).toHaveAttribute("aria-valuetext", "Not set");
    await expect(tools.getByRole("spinbutton")).not.toHaveAttribute("placeholder", "Unlimited");
  });

  await check("9 the top value can be chosen from Unlimited", async ({ row, page }) => {
    const tools = row("Tool calls in one turn"), slider = tools.getByRole("slider");
    await slider.scrollIntoViewIfNeeded();
    const box = await slider.boundingBox();
    await page.mouse.click(box.x + box.width - 1, box.y + box.height / 2);
    await expect(tools.getByRole("spinbutton")).toHaveValue("500");
  });

  await check("10 a wide slider holds still under a drag and reaches zero", async ({ row, page }) => {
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

  await check("11 and 12 an out-of-range limit is said plainly and tied to its field", async ({ row, limits }) => {
    const tools = row("Tool calls in one turn"), number = tools.getByRole("spinbutton");
    limits.refuse = 400;
    await number.fill("900");
    await number.press("Enter");
    await tools.getByRole("alert").filter({ hasText: /^Enter a whole number from 1 to 500\.$/ }).waitFor();
    await expect(number).toHaveAttribute("aria-invalid", "true");
    await expect(number).toHaveAccessibleDescription(/Enter a whole number from 1 to 500\./);
  });

  await check("13 two limits saved together are both kept", async ({ row, limits }) => {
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

  await check("14 a saved value shows even when the re-read fails", async ({ row, limits }) => {
    limits.downAfterWrite = true;
    const tools = row("Tool calls in one turn"), number = tools.getByRole("spinbutton");
    await number.fill("40");
    await number.press("Enter");
    await tools.getByText("Saved. New turns will use it.").waitFor();
    await expect(number).toHaveValue("40");
  });

  await check("15 a limit refused after leaving is still reported", async ({ page, row, limits, away }) => {
    limits.delay = 1500;
    limits.refuse = 503;
    const number = row("Tool calls in one turn").getByRole("spinbutton");
    await number.fill("40");
    await number.press("Enter");
    await away();
    await page.getByText("Tool calls in one turn was not saved. The cluster is not ready.").waitFor();
  });

  await check("16 a typed time is saved on Back", async ({ page, from, away, back }) => {
    await away();
    await back();
    await from.focus();
    await from.fill("21:00");
    await page.goBack();
    await page.getByRole("heading", { name: "System settings", level: 1 }).waitFor();
    await expect.poll(async () => (await prefs()).quietStart).toBe("21:00");
  });

  await check("17 the page holds GitHub's place while it answers", async ({ page, toggle }) => {
    await page.route("**/v1/github", async route => { await sleep(1500); await route.fulfill({ json: { connected: false, pending: false } }).catch(() => {}); });
    await page.reload();
    const below = toggle("Show tool activity in chat");
    await page.getByRole("region", { name: "Latest in Files" }).waitFor();
    await sleep(300);
    const before = await below.boundingBox();
    await page.getByText("Not connected", { exact: true }).waitFor();
    assert.deepEqual(await below.boundingBox(), before);
  }, { live: true });

  await check("18 wide screens show two columns", async ({ page }) => {
    for (const width of [1440, 1920]) {
      await page.setViewportSize({ width, height: 950 });
      const columns = await page.locator(".hb-columns").evaluate(el => getComputedStyle(el).gridTemplateColumns.split(" ").length);
      assert.equal(columns, 2, `${columns} columns at ${width}`);
    }
  });

  await check("19 phone links are big enough to tap", async ({ page }) => {
    for (const link of [page.getByRole("link", { name: /^System settings/ }), page.getByRole("region", { name: "Latest in Files" }).locator(".hb-setting-label a").first()]) {
      const box = await link.boundingBox();
      assert.ok(box.height >= 44, `${await link.textContent()} is ${box.height}px`);
    }
  }, { context: { viewport: { width: 390, height: 844 }, hasTouch: true } });

  await check("20 a slow GitHub answer does not hold the page", async ({ page }) => {
    await page.route("**/v1/github", async route => {
      if (route.request().method() === "POST") await sleep(5000);
      await route.fulfill({ json: { connected: false, pending: false } }).catch(() => {});
    });
    await page.reload();
    await page.getByRole("button", { name: "Connect GitHub" }).click();
    await page.getByRole("link", { name: /^System settings/ }).click();
    await page.getByRole("heading", { name: "System settings", level: 1 }).waitFor({ timeout: 2000 });
  }, { live: true });

  // Long waits are cut short, so a request with no answer is given up soon.
  const hasty = page => page.addInitScript(() => {
    const real = AbortSignal.timeout.bind(AbortSignal);
    AbortSignal.timeout = ms => real(Math.min(ms, 1500));
  });

  await check("21 a save that gets no answer does not hold up the next", async ({ page, toggle, alert }) => {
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

  await check("22 a limit that gets no answer does not hold the settings pages", async ({ page, row, away }) => {
    await page.route(url => url.pathname.startsWith("/v1/settings/"), () => {});
    const number = row("Tool calls in one turn").getByRole("spinbutton");
    await number.fill("40");
    await number.press("Enter");
    await away();
    await page.getByRole("region", { name: "Restart needed (config.toml)" }).waitFor({ timeout: 4000 });
  }, { live: true });

  await check("23 signing out waits for a save on its way", async ({ page, toggle, prefWrites }) => {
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

  await check("24 one quiet time leaves the other as someone else set it", async ({ page, from }) => {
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

  await check("25 a zone saved in another tab hands focus to the list", async ({ page, zone }) => {
    await page.getByRole("button", { name: "Use this zone" }).focus();
    await post("/v1/hearth/preferences", { timezone: "Asia/Tokyo" });
    await expect(page.getByRole("button", { name: "Use this zone" })).toHaveCount(0);
    await expect(zone).toBeFocused();
  }, { saved: { timezone: "" } });

  await check("26 the page holds still where GitHub is not set up", async ({ page, toggle }) => {
    await page.route("**/v1/github", async route => { await sleep(1000); await route.fulfill({ status: 404, json: { error: "not found" } }).catch(() => {}); });
    await page.reload();
    await page.getByText("Checking your connection…").waitFor();
    const before = await toggle("Show tool activity in chat").boundingBox();
    await page.getByText("GitHub is not set up on this node.").waitFor();
    assert.deepEqual(await toggle("Show tool activity in chat").boundingBox(), before);
  }, { live: true });

  await check("27 a held quiet time is tied to its fields, and goes with them", async ({ from, until, alert }) => {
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

  await check("28 a limit whose answer is lost is still saved", async ({ page, row, limits }) => {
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

  await check("29 a change made elsewhere mid-save is kept", async ({ toggle, prefWrites }) => {
    const writes = await prefWrites();
    writes.delay = 1200;
    await toggle("Delivery sound").click();
    await expect.poll(() => writes.sent.length).toBe(1);
    await post("/v1/hearth/preferences", { timezone: "Asia/Tokyo" });
    await expect.poll(async () => (await prefs()).sound).toBe(false);
    assert.equal((await prefs()).timezone, "Asia/Tokyo");
  });

  await check("30 a node on an older version is told nothing and loses nothing", async ({ page, toggle, alert }) => {
    const whole = [];
    page.on("request", request => { if (request.method() === "POST" && request.url().endsWith("/v1/hearth/settings")) whole.push(request.postDataJSON()); });
    await page.route("**/v1/hearth/preferences", route => route.fulfill({ status: 404, json: { error: "not found" } }));
    await toggle("Delivery sound").click();
    await expect(alert("different versions. Reload the page")).toBeVisible();
    await expect(toggle("Delivery sound")).toBeChecked();
    assert.deepEqual(whole, []);
    assert.deepEqual(await prefs(), usual);
  });

  assert.deepEqual(failures, []);
});
