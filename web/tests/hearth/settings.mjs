// Settings and System settings: every control, refused saves, other people's changes and narrow screens.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertTapArea, openSettings, workshop } from "./workshop.mjs";

const toolsKey = "compute.limits.max_tool_calls_per_turn", tailKey = "compute.context.tail_tokens";

// The sample node has no cluster settings, so they are answered here.
function limits() {
  const state = { writer: true, revision: 7, writes: [], fail: undefined, race: false, down: false };
  const fresh = () => [
    { key: toolsKey, tier: 1, kind: "int", set: true, value: 0, source: "file", min: 1, max: 500, default: 30, file_value: 0, zero_means: "unlimited", can_write: state.writer },
    { key: tailKey, tier: 1, kind: "int", set: true, value: 4000, source: "file", min: 1, max: 1000000, default: 4000, file_value: 4000, can_write: state.writer },
    { key: "gateway.http.port", tier: 3, kind: "int", set: true, source: "file", ...(state.writer ? { value: 8080, toml: "[gateway.http]\nport = 8080" } : {}) },
    { key: "gateway.telegram.token_ref", tier: 3, kind: "string", secret: true, set: true, source: "file" },
  ];
  let rows = fresh();
  state.reset = writer => { state.writer = writer; rows = fresh(); };
  state.handle = async route => {
    const request = route.request(), url = new URL(request.url()), method = request.method();
    if (url.pathname === "/v1/settings") {
      if (state.down) return route.fulfill({ status: 503, json: { error: "settings: the cluster is not ready, retry" } });
      return route.fulfill({ json: { revision: state.revision, can_write: state.writer, settings: rows } });
    }
    const key = decodeURIComponent(url.pathname.slice("/v1/settings/".length)), row = rows.find(r => r.key === key);
    if (state.fail) {
      const status = state.fail; state.fail = undefined;
      return route.fulfill({ status, json: { error: "settings: value out of bounds: compute.context.tail_tokens must exceed the summary budget (600)" } });
    }
    const change = (value, extra) => { state.revision++; rows = rows.map(r => r.key === key ? { ...r, value, ...extra } : r); };
    if (state.race) {
      state.race = false;
      change(row.value === 99 ? 98 : 99, { source: "stored", updated_by: "user:sam", updated_at: "2026-12-17T10:05:00Z" });
      return route.fulfill({ status: 409, json: { error: "settings changed; reload and try again" } });
    }
    const before = row.value;
    if (method === "PUT") {
      const body = request.postDataJSON();
      state.writes.push({ method, key, ...body });
      assert.equal(body.revision, state.revision);
      change(body.value, { source: "stored", updated_by: "user:james", updated_at: "2026-12-17T10:00:00Z" });
      return route.fulfill({ json: { key, revision: state.revision, before, after: body.value, source: "stored" } });
    }
    state.writes.push({ method, key, revision: Number(url.searchParams.get("revision")) });
    change(row.file_value, { source: "file", updated_by: undefined, updated_at: undefined });
    return route.fulfill({ json: { key, revision: state.revision, before, after: row.file_value, source: "file" } });
  };
  return state;
}
const routeSettings = (target, node) => target.route(url => url.pathname === "/v1/settings" || url.pathname.startsWith("/v1/settings/"), node.handle);

await workshop(async ({ browser, origin, post, snapshot }) => {
  const context = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const page = await context.newPage();
  const node = limits();
  await routeSettings(page, node);
  const button = name => page.getByRole("button", { name, exact: true });
  const toggle = name => page.getByRole("switch", { name, exact: true });
  const said = text => page.getByRole("status").filter({ hasText: text });
  const refused = text => page.getByRole("alert").filter({ hasText: text });
  const prefs = async () => (await snapshot()).prefs;

  await page.goto(origin);
  await page.getByRole("heading", { name: "Bracken", exact: true }).waitFor();

  // Nothing has been saved yet, so a browser elsewhere is offered its own zone rather than a seeded one.
  const chicago = await browser.newPage({ serviceWorkers: "block", timezoneId: "America/Chicago" });
  await chicago.goto(origin + "/settings/delivery");
  await expect(chicago.getByRole("combobox", { name: "Time zone", exact: true })).toHaveValue("America/Chicago");
  await chicago.close();

  await openSettings(page);
  await page.getByRole("heading", { name: "Settings", exact: true, level: 1 }).waitFor();
  await expect(page.locator(".hb-chat-panel")).toBeVisible();

  // Time zone: offered, saved on request, saved on change, and put back when refused.
  const zone = page.getByRole("combobox", { name: "Time zone", exact: true });
  await expect(zone).toHaveValue("UTC");
  await expect(zone).toHaveAccessibleDescription("Schedules and quiet hours follow this zone.");
  await button("Use this zone").click();
  await said("Saved.").waitFor();
  assert.equal((await prefs()).timezone, "UTC");
  await expect(button("Use this zone")).toHaveCount(0);
  await zone.selectOption("Europe/London");
  await expect.poll(async () => (await prefs()).timezone).toBe("Europe/London");
  const refuse = route => route.fulfill({ status: 500, json: { error: "the node is busy" } });
  await page.route("**/v1/hearth/preferences", refuse);
  await zone.focus();
  await zone.selectOption("Asia/Tokyo");
  await refused("Not saved. The node is busy").waitFor();
  await expect(zone).toHaveValue("Europe/London");
  await expect(zone).toBeFocused();
  const sound = toggle("Delivery sound"), before = await sound.isChecked();
  await sound.click();
  await refused("Not saved. The node is busy").nth(1).waitFor();
  assert.equal(await sound.isChecked(), before, "a refused switch stayed moved");
  await expect(sound).toBeFocused();
  await page.unroute("**/v1/hearth/preferences", refuse);
  await sound.click();
  await expect.poll(async () => (await prefs()).sound).toBe(!before);
  await expect(sound).toBeChecked({ checked: !before });
  await button("Play sample sound").click();

  // Quiet hours save as they change, and the times when their field is left.
  const quiet = toggle("Quiet hours"), from = page.getByLabel("Quiet from", { exact: true }), until = page.getByLabel("Quiet until", { exact: true });
  if (await quiet.isChecked()) await quiet.click();
  await expect(from).toHaveCount(0);
  await quiet.click();
  await expect.poll(async () => (await prefs()).quietStart).toBe("22:00");
  await from.fill("21:30");
  assert.equal((await prefs()).quietStart, "22:00", "saved before the field was left");
  await from.blur();
  await expect.poll(async () => (await prefs()).quietStart).toBe("21:30");
  await until.fill("06:30");
  await until.press("Enter");
  await expect.poll(async () => (await prefs()).quietEnd).toBe("06:30");
  await page.reload();
  await expect(from).toHaveValue("21:30");
  await expect(until).toHaveValue("06:30");
  await until.fill("21:30");
  await until.blur();
  await refused("Not saved yet. Start and end must be different.").waitFor();
  assert.equal((await prefs()).quietEnd, "06:30");
  await until.fill("06:30");
  await until.blur();

  // Preferences have no revision, so what is typed here wins over a change made meanwhile.
  await from.fill("20:00");
  await post("/v1/hearth/settings", { ...await prefs(), quietStart: "23:15" });
  await page.waitForTimeout(2600);
  await expect(from).toHaveValue("20:00");
  await from.blur();
  await expect.poll(async () => (await prefs()).quietStart).toBe("20:00");
  // A change to something else is kept when this one saves.
  await post("/v1/hearth/settings", { ...await prefs(), timezone: "Asia/Kolkata" });
  await from.fill("22:45");
  await from.blur();
  await expect.poll(async () => (await prefs()).quietStart).toBe("22:45");
  assert.equal((await prefs()).timezone, "Asia/Kolkata");
  await quiet.click();
  await expect.poll(async () => (await prefs()).quietStart).toBe("");
  await expect(from).toHaveCount(0);

  // Browser settings stay after a reload.
  const appearance = page.getByRole("group", { name: "Appearance", exact: true });
  await appearance.getByRole("radio", { name: "Dark", exact: true }).check();
  await expect(page.locator(".hb")).toHaveAttribute("data-theme", "dark");
  await appearance.getByRole("radio", { name: "System", exact: true }).check();
  const switches = ["Follow my time of day", "Let the house move", "Show tool activity in chat"];
  const were = [];
  for (const name of switches) { were.push(await toggle(name).isChecked()); await toggle(name).click(); }
  await page.reload();
  for (const [i, name] of switches.entries()) {
    await expect(toggle(name)).toBeChecked({ checked: !were[i] });
    await toggle(name).focus();
    await page.keyboard.press("Space");
    await expect(toggle(name)).toBeChecked({ checked: were[i] });
  }

  await expect(page.getByText("Always on", { exact: true })).toBeVisible();
  await expect(button("Use sample owner")).toBeVisible();
  await expect(button("Use sample reviewer")).toBeVisible();
  const demoGitHub = page.getByRole("region", { name: "GitHub connection" });
  await demoGitHub.getByText("Available in a live workshop", { exact: true }).waitFor();
  assert.equal(await demoGitHub.getByRole("button").count(), 0);
  await expect(page.getByRole("link", { name: "Schedules", exact: true }).last()).toHaveAttribute("href", "/schedules");
  await expect(page.getByRole("link", { name: "Open Files", exact: true })).toHaveAttribute("href", "/artifacts");
  // The Inbox and the old panel's switch are gone.
  await expect(page.getByRole("main").getByText(/Inbox|Today panel/)).toHaveCount(0);

  // Limits: who changed them, refusals, someone else's change and focus.
  const tools = page.getByRole("form", { name: "Tool calls in one turn" }), tail = page.getByRole("form", { name: "Recent chat to reread, in tokens" });
  const toolsBox = tools.getByRole("spinbutton"), tailBox = tail.getByRole("spinbutton");
  await expect(toolsBox).toHaveAttribute("placeholder", "Unlimited");
  await expect(tools.getByRole("slider")).toHaveAttribute("aria-valuetext", "Unlimited");
  await expect(tools.getByRole("button")).toHaveCount(0);
  await toolsBox.fill("25");
  assert.equal(node.writes.length, 0, "a limit saved before Save");
  await tools.getByRole("button", { name: "Save" }).click();
  await tools.getByText("Saved. New turns will use it.").waitFor();
  assert.deepEqual(node.writes.at(-1), { method: "PUT", key: toolsKey, value: 25, revision: 7 });
  await tools.getByText("Changed by user:james on 17 Dec 2026").waitFor();
  await expect(toolsBox).toBeFocused();
  const slider = tail.getByRole("slider");
  await slider.focus();
  for (let i = 0; i < 3; i++) await page.keyboard.press("ArrowRight");
  assert.ok(Number(await tailBox.inputValue()) > 4000, "the slider did not move the number");
  await expect(slider).toBeFocused();
  await tail.getByRole("button", { name: "Undo" }).click();
  await expect(tailBox).toHaveValue("4000");
  await expect(tailBox).toBeFocused();
  await tailBox.fill("300");
  node.fail = 400;
  await tailBox.press("Enter");
  await tail.getByRole("alert").filter({ hasText: /^Must exceed the summary budget/ }).waitFor();
  await expect(tailBox).toHaveValue("300");
  await expect(tailBox).toBeFocused();
  node.race = true;
  await tailBox.fill("5000");
  await tail.getByRole("button", { name: "Save" }).click();
  await tail.getByRole("alert").filter({ hasText: "This changed after you opened it" }).waitFor();
  await expect(tailBox).toHaveValue("99");
  await tail.getByText("Changed by user:sam").waitFor();
  await expect(tailBox).toBeFocused();
  // Their change can also arrive with another row's save, before this one is sent.
  await toolsBox.fill("30");
  await tailBox.fill("6000");
  node.race = true;
  await tail.getByRole("button", { name: "Save" }).click();
  await tail.getByRole("alert").filter({ hasText: "This changed after you opened it" }).waitFor();
  await expect(toolsBox).toHaveValue("30");
  await tools.getByRole("button", { name: "Undo" }).click();
  await tail.getByRole("button", { name: "Use file value" }).click();
  await tail.getByText("Back to the config.toml value.").waitFor();
  await expect(tailBox).toHaveValue("4000");
  await expect(tail.getByRole("button")).toHaveCount(0);
  await expect(tailBox).toBeFocused();

  // System settings: copy the line, secrets hidden, and a failed load can be retried.
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.getByRole("link", { name: "System settings", exact: true }).click();
  await page.getByRole("heading", { name: "System settings", exact: true, level: 1 }).waitFor();
  await expect(page.locator(".hb-chat-panel")).toBeVisible();
  await page.getByRole("button", { name: "Copy TOML for gateway.http.port" }).click();
  await said("Copied: gateway.http.port").waitFor();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), "[gateway.http]\nport = 8080");
  await page.getByRole("listitem").filter({ hasText: "gateway.telegram.token_ref" }).getByText("Hidden", { exact: true }).waitFor();
  node.down = true;
  await page.reload();
  await page.getByRole("link", { name: "Back to Settings" }).waitFor();
  node.down = false;
  await page.goto(origin + "/settings/delivery");
  node.down = true;
  await page.reload();
  await page.getByText("Available in a live workshop").first().waitFor();

  // A live workshop: push, GitHub, install, learned proposals, sign out, and a read-only account.
  const live = await browser.newPage({ serviceWorkers: "block" });
  await live.route(url => url.pathname === "/v1/hearth", async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), demo: false } });
  });
  const readOnly = limits();
  readOnly.reset(false);
  await routeSettings(live, readOnly);
  let status = { connected: false, pending: false }, reads = 0, connects = 0, disconnects = 0, disabled = false, offline = false;
  await live.route("**/v1/github", route => {
    const method = route.request().method();
    if (disabled) return route.fulfill({ status: 404, json: { error: "disabled" } });
    if (method === "POST") {
      connects++;
      status = { ...status, pending: true, flow: "pending" };
      return route.fulfill({ json: { url: "https://github.com/login/device", code: "ABCD-EFGH" } });
    }
    if (method === "DELETE") {
      disconnects++;
      status = { connected: false, pending: false };
      return route.fulfill({ status: 204 });
    }
    reads++;
    return offline ? route.fulfill({ status: 503, json: { error: "offline" } }) : route.fulfill({ json: status });
  });
  readOnly.down = true;
  await live.goto(origin + "/settings/delivery");
  await live.getByRole("alert").filter({ hasText: "The cluster is not ready" }).waitFor();
  readOnly.down = false;
  await live.getByRole("button", { name: "Retry", exact: true }).click();
  await live.getByText("You can see these limits but not change them.").waitFor();
  assert.equal(await live.getByRole("spinbutton").count() + await live.getByRole("slider").count(), 0);
  await expect(live.getByRole("link", { name: "Review learned proposals" })).toHaveAttribute("href", "/learned");
  await live.getByRole("button", { name: "Install Hob" }).click();
  await live.getByText(/Add to Home Screen/).waitFor();

  const push = live.getByRole("switch", { name: "Push notifications", exact: true });
  await push.waitFor();
  const calls = [];
  const { user_id: pushUser } = await (await live.request.get(origin + "/v1/session")).json();
  await live.route("**/v1/push", route => {
    const method = route.request().method();
    calls.push(method);
    if (method === "GET") return route.fulfill({ json: { public_key: "AAAA" } });
    if (method === "POST") return route.fulfill({ json: { binding_id: "binding-1", expires_at: new Date(Date.now() + 86_400_000).toISOString(), user_id: pushUser } });
    return route.fulfill({ status: 204 });
  });
  await live.evaluate(() => {
    const subscription = { endpoint: "https://push.example/hob", unsubscribe: async () => { current = null; return true; }, toJSON: () => ({ endpoint: "https://push.example/hob", keys: { p256dh: "key", auth: "auth" } }) };
    let current = null;
    const pushManager = { getSubscription: async () => current, subscribe: async () => (current = subscription) };
    const registration = { pushManager, getNotifications: async () => [] };
    Object.defineProperty(navigator, "serviceWorker", { configurable: true, value: { ready: Promise.resolve(registration), getRegistration: async () => registration } });
    window.endAlerts = subscription.unsubscribe;
    Notification.requestPermission = () => new Promise(resolve => { window.answerPermission = resolve; });
  });
  const asked = () => live.waitForFunction(() => typeof window.answerPermission === "function");
  await push.click();
  await asked();
  await expect(push).toBeChecked();
  await live.evaluate(() => window.answerPermission("granted"));
  await live.getByText("Attention requests and outcomes you asked for. This device only.", { exact: true }).waitFor();
  assert.deepEqual(calls, ["GET", "POST"]);
  await push.click();
  await expect(push).not.toBeChecked();
  await expect(push).toBeEnabled();
  assert.deepEqual(calls, ["GET", "POST", "DELETE"]);
  // Another tab signing out ends the alerts while they are being turned on.
  await live.route("**/v1/push", async route => {
    if (route.request().method() === "POST") await live.evaluate(() => window.endAlerts());
    return route.fallback();
  });
  await push.click();
  await live.evaluate(() => window.answerPermission("granted"));
  await live.getByText("Notifications were turned off meanwhile. Try again.", { exact: true }).waitFor();
  await expect(push).not.toBeChecked();
  await live.evaluate(() => { delete window.answerPermission; });
  await push.click();
  await asked();
  await live.evaluate(() => window.answerPermission("denied"));
  await live.getByText("Notifications are blocked. You can change this in your browser or device settings.", { exact: true }).waitFor();
  await expect(push).not.toBeChecked();

  const panel = live.getByRole("region", { name: "GitHub connection" });
  const connect = panel.getByRole("button", { name: "Connect GitHub", exact: true }), disconnect = panel.getByRole("button", { name: "Disconnect", exact: true });
  await panel.getByText("Not connected", { exact: true }).waitFor();
  for (const flow of ["denied", "expired", "failed", "connected"]) {
    await connect.click();
    await panel.getByText("ABCD-EFGH", { exact: true }).waitFor();
    await expect(connect).toBeDisabled();
    await expect(connect).toBeFocused();
    status = flow === "connected" ? { connected: true, pending: false, login: "alice-gh", flow } : { connected: false, pending: false, flow };
    await panel.getByText(flow === "connected" ? "Connected as alice-gh" : `GitHub authorisation ${flow === "denied" ? "was denied" : flow}. Connect again to retry.`, { exact: true }).waitFor();
    assert.equal(await panel.getByText("ABCD-EFGH", { exact: true }).count(), 0);
  }
  const settled = reads;
  await live.waitForTimeout(2500);
  assert.equal(reads, settled, "connected account kept polling");
  await live.reload();
  await panel.getByText("Connected as alice-gh", { exact: true }).waitFor();
  await disconnect.click();
  await panel.getByText("Not connected", { exact: true }).waitFor();
  await expect(connect).toBeFocused();
  await connect.click();
  await panel.getByText("ABCD-EFGH", { exact: true }).waitFor();
  await disconnect.click();
  await panel.getByText("Not connected", { exact: true }).waitFor();
  assert.deepEqual([connects, disconnects], [5, 2]);
  offline = true;
  await live.reload();
  await panel.getByRole("alert").filter({ hasText: "Could not check" }).waitFor();
  offline = false;
  await panel.getByRole("button", { name: "Retry status", exact: true }).click();
  await panel.getByText("Not connected", { exact: true }).waitFor();
  await expect(connect).toBeFocused();
  disabled = true;
  const gone = live.waitForResponse(response => new URL(response.url()).pathname === "/v1/github" && response.status() === 404);
  await live.reload();
  await gone;
  await panel.getByText("GitHub is not set up on this node.").waitFor();
  await expect(panel.getByRole("button")).toHaveCount(0);
  let signedOut = 0;
  await live.route("**/v1/session", route => route.request().method() === "DELETE" ? (signedOut++, route.fulfill({ json: { status: "ok" } })) : route.fallback());
  const reloaded = live.waitForEvent("load");
  await live.getByRole("button", { name: "Sign out", exact: true }).click();
  await reloaded;
  assert.ok(signedOut, "sign out sent nothing");
  await live.close();

  // Every width, light and dark, with long unbroken words.
  const long = "Supercalifragilisticexpialidocious".repeat(3);
  for (const colorScheme of ["light", "dark"]) for (const width of [1440, 1024, 390, 320]) {
    const phone = width < 500;
    const sized = await browser.newContext({ viewport: { width, height: 844 }, colorScheme, hasTouch: phone, isMobile: phone, serviceWorkers: "block" });
    const view = await sized.newPage(), answers = limits();
    await routeSettings(view, answers);
    await view.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch(), data = await response.json();
      await route.fulfill({ response, json: { ...data, deliveries: (data.deliveries || []).map(d => ({ ...d, title: long })) } });
    });
    for (const path of ["/settings/delivery", "/settings/system"]) {
      await view.goto(origin + path);
      await view.getByRole("heading", { level: 1 }).waitFor();
      await view.getByText(path.endsWith("system") ? "gateway.http.port" : "Tool calls in one turn").first().waitFor();
      assert.equal(await view.getByRole("heading", { level: 1 }).count(), 1);
      const over = await view.evaluate(() => Math.max(...[document.documentElement, document.querySelector("#root"), document.querySelector("#hearth-main")].map(el => el.scrollWidth - el.clientWidth)));
      assert.ok(over <= 0, `${path} at ${width} scrolls sideways by ${over}px`);
      if (width !== 320) await assertHobAccessibility(view);
    }
    if (width === 390) {
      await view.goto(origin + "/settings/delivery");
      await view.getByRole("form", { name: "Tool calls in one turn" }).getByRole("spinbutton").fill("12");
      for (const [name, target] of [
        ["switch", view.getByRole("switch", { name: "Quiet hours" })],
        ["theme", view.getByText("Light", { exact: true })],
        ["number", view.getByRole("spinbutton").first()],
        ["slider", view.getByRole("slider").first()],
        ["save", view.getByRole("button", { name: "Save", exact: true })],
        ["zone", view.getByRole("combobox", { name: "Time zone" })],
      ]) {
        await target.scrollIntoViewIfNeeded();
        await assertTapArea(name, target);
      }
    }
    await sized.close();
  }
  console.log("settings: passed");
});
