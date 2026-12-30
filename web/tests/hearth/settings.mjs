// Settings: time zone, quiet hours, notifications and the GitHub connection.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { openSettings, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  // The time zone starts as the browser's, so it is pinned.
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const button = (name) => page.getByRole("button", { name, exact: true });
  let demoGitHubRequests = 0;
  await page.route("**/v1/github", route => {
    demoGitHubRequests++;
    return route.fulfill({ status: 404, json: { error: "disabled" } });
  });
  await page.goto(origin);
  await page.getByRole("heading", { name: "Bracken", exact: true }).waitFor();
  // Nothing has been saved yet, so a browser elsewhere is offered its own zone rather than a seeded one.
  const chicago = await browser.newPage({ serviceWorkers: "block", timezoneId: "America/Chicago" });
  await chicago.goto(origin + "/settings/delivery");
  await expect(chicago.getByRole("combobox", { name: "Time zone", exact: true })).toHaveValue("America/Chicago");
  await chicago.close();
  await openSettings(page);
  const quietHours = page.getByRole("switch", { name: "Quiet hours", exact: true });
  await quietHours.waitFor();
  if (await quietHours.isChecked()) await quietHours.click();
  assert.equal(await page.getByLabel("Quiet from", { exact: true }).count(), 0);
  assert.equal(await page.getByLabel("Quiet until", { exact: true }).count(), 0);
  // The time zone has its own row; Quiet hours only holds the quiet times.
  const timezone = page.locator("section.hb-timezone-line").getByRole("combobox", { name: "Time zone", exact: true });
  assert.equal(await timezone.evaluate(el => el.tagName), "SELECT");
  assert.equal(await timezone.inputValue(), "UTC");
  await expect(timezone).toHaveAccessibleDescription("Schedules and quiet hours follow this zone.");
  // Quiet hours is its switch row plus the quiet-time fields under it, where the time zone used to sit.
  const quietBox = page.locator("section.hb-pref-line:has(#quiet-hours-label), .hb-quiet-fields");
  assert.equal(await page.getByText("Always on", { exact: true }).evaluate(el => el.classList.contains("hb-badge")), false);
  await quietHours.click();
  assert.ok(await quietHours.isChecked());
  await quietBox.getByLabel("Quiet from", { exact: true }).waitFor();
  assert.equal(await quietBox.getByRole("combobox").count(), 0, "Quiet hours still holds the time zone");
  await page.getByLabel("Quiet from", { exact: true }).fill("21:30");
  await page.getByLabel("Quiet until", { exact: true }).fill("06:30");
  await button("Save preferences").click();
  await page.getByRole("status").filter({ hasText: "Preferences saved." }).waitFor();
  await page.reload();
  assert.ok(await quietHours.isChecked());
  assert.equal(await page.getByLabel("Quiet from", { exact: true }).inputValue(), "21:30");
  assert.equal(await page.getByLabel("Quiet until", { exact: true }).inputValue(), "06:30");
  await quietHours.click();
  await button("Save preferences").click();
  await page.getByRole("status").filter({ hasText: "Preferences saved." }).waitFor();
  await page.reload();
  assert.equal(await quietHours.isChecked(), false);
  assert.equal(await page.getByLabel("Quiet from", { exact: true }).count(), 0);
  assert.equal(await page.getByLabel("Quiet until", { exact: true }).count(), 0);
  const demoGitHub = page.getByRole("region", { name: "GitHub connection" });
  await demoGitHub.getByText("Not connected", { exact: true }).waitFor();
  await demoGitHub.getByText("Available in a live workshop", { exact: true }).waitFor();
  assert.equal(await demoGitHub.getByRole("button").count(), 0);
  assert.equal(demoGitHubRequests, 0);

  await page.setViewportSize({width:390,height:844});
  const tabBar = page.locator(".hb-tabbar");
  await page.goto(origin + "/settings/delivery");
  await page.getByRole("heading", { name: "Settings", exact: true }).waitFor();
  for (const height of [844, 667, 760]) {
    await page.setViewportSize({ width: 390, height });
    assert.ok(await page.locator(".hb-settings-form").evaluate(el => el.scrollWidth <= el.clientWidth), "Settings controls overflowed on mobile");
    const root = page.locator("#root");
    await root.evaluate(el => { el.scrollTop = 0; });
    const pinned = async () => {
      const box = await tabBar.boundingBox();
      assert.ok(Math.abs(box.y + box.height - height) <= 1, "tab bar left the viewport bottom");
    };
    await pinned();
    await root.evaluate(el => { el.scrollTop = el.scrollHeight; });
    assert.ok(await root.evaluate(el => el.scrollTop > 0), "Settings did not scroll");
    await pinned();
    await button("Save preferences").scrollIntoViewIfNeeded();
    const save = await button("Save preferences").boundingBox();
    const bar = await tabBar.boundingBox();
    // Scrolling can leave a sub-pixel offset at the top edge.
    assert.ok(save.y > -1, "Save preferences is above the viewport");
    assert.ok(save.y + save.height <= bar.y, "Save preferences is covered by the tab bar");
    assert.ok(await button("Save preferences").evaluate(el => {
      const box = el.getBoundingClientRect();
      return el.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2));
    }), "Save preferences cannot be tapped");
  }

  const githubPage = await browser.newPage({ serviceWorkers: "block" });
  await githubPage.route(url => url.pathname === "/v1/hearth", async route => {
    const response = await route.fetch();
    const snapshot = await response.json();
    await route.fulfill({ response, json: { ...snapshot, demo: false } });
  });
  let githubStatus = { connected: false, pending: false };
  let githubReads = 0, githubConnects = 0, githubDisconnects = 0;
  let githubDisabled = false, githubOffline = false;
  await githubPage.route("**/v1/github", route => {
    const method = route.request().method();
    assert.equal(new URL(route.request().url()).search, "");
    if (githubDisabled) return route.fulfill({ status: 404, json: { error: "disabled" } });
    if (method === "POST") {
      githubConnects++;
      githubStatus = { ...githubStatus, pending: true, flow: "pending" };
      return route.fulfill({ json: { url: "https://github.com/login/device", code: "ABCD-EFGH" } });
    }
    if (method === "DELETE") {
      githubDisconnects++;
      githubStatus = { connected: false, pending: false };
      return route.fulfill({ status: 204 });
    }
    githubReads++;
    return githubOffline ? route.fulfill({ status: 503, json: { error: "offline" } }) : route.fulfill({ json: githubStatus });
  });
  await githubPage.goto(origin + "/settings/delivery");
  const pushSwitch = githubPage.getByRole("switch", { name: "Push notifications", exact: true });
  await pushSwitch.waitFor();
  assert.equal(await pushSwitch.isChecked(), false);
  // The browser's permission prompt and push service are stubbed; the node's push API is routed.
  const pushCalls = [];
  const { user_id: pushUser } = await (await githubPage.request.get(origin + "/v1/session")).json();
  await githubPage.route("**/v1/push", route => {
    const method = route.request().method();
    pushCalls.push(method);
    if (method === "GET") return route.fulfill({ json: { public_key: "AAAA" } });
    if (method === "POST") return route.fulfill({ json: { binding_id: "binding-1", expires_at: new Date(Date.now() + 86_400_000).toISOString(), user_id: pushUser } });
    return route.fulfill({ status: 204 });
  });
  await githubPage.evaluate(() => {
    const subscription = { endpoint: "https://push.example/hob", toJSON: () => ({ endpoint: "https://push.example/hob", keys: { p256dh: "key", auth: "auth" } }) };
    let current = null;
    const pushManager = { getSubscription: async () => current, subscribe: async () => (current = subscription) };
    Object.defineProperty(navigator, "serviceWorker", { configurable: true, value: { ready: Promise.resolve({ pushManager }) } });
    Notification.requestPermission = () => new Promise(resolve => { window.answerPermission = resolve; });
  });
  await pushSwitch.click();
  await githubPage.waitForFunction(() => typeof window.answerPermission === "function");
  assert.equal(await pushSwitch.isChecked(), true, "the switch did not move while permission was pending");
  await githubPage.evaluate(() => window.answerPermission("granted"));
  await githubPage.getByText("Attention requests and outcomes you asked for. This device only.", { exact: true }).waitFor();
  assert.equal(await pushSwitch.isChecked(), true, "the switch did not stay on after subscribing");
  assert.deepEqual(pushCalls, ["GET", "POST"]);
  await pushSwitch.click();
  await githubPage.waitForFunction(() => document.querySelector('[role=switch][aria-labelledby="push-label"]')?.getAttribute("aria-checked") === "false" && !document.querySelector('[role=switch][aria-labelledby="push-label"]').disabled);
  assert.deepEqual(pushCalls, ["GET", "POST", "DELETE"]);
  await githubPage.evaluate(() => { delete window.answerPermission; });
  await pushSwitch.click();
  await githubPage.waitForFunction(() => typeof window.answerPermission === "function");
  assert.equal(await pushSwitch.isChecked(), true);
  await githubPage.evaluate(() => window.answerPermission("denied"));
  await githubPage.getByText("Notifications are blocked. You can change this in your browser or device settings.", { exact: true }).waitFor();
  assert.equal(await pushSwitch.isChecked(), false, "a denied permission left the switch on");
  await githubPage.unroute("**/v1/push");
  await githubPage.getByRole("switch", { name: "Quiet hours", exact: true }).waitFor();

  const githubPanel = githubPage.getByRole("region", { name: "GitHub connection" });
  const connectGitHub = githubPanel.getByRole("button", { name: "Connect GitHub", exact: true });
  const disconnectGitHub = githubPanel.getByRole("button", { name: "Disconnect", exact: true });
  await githubPanel.getByText("Not connected", { exact: true }).waitFor();
  for (const flow of ["denied", "expired", "failed", "connected"]) {
    await connectGitHub.click();
    await githubPanel.getByText("ABCD-EFGH", { exact: true }).waitFor();
    assert.equal(await githubPanel.getByRole("link").getAttribute("href"), "https://github.com/login/device");
    assert.ok(await connectGitHub.isDisabled());
    githubStatus = flow === "connected" ? { connected: true, pending: false, login: "alice-gh", flow } : { connected: false, pending: false, flow };
    await githubPanel.getByText(flow === "connected" ? "Connected as alice-gh" : `GitHub authorisation ${flow === "denied" ? "was denied" : flow}. Connect again to retry.`, { exact: true }).waitFor();
    assert.equal(await githubPanel.getByText("ABCD-EFGH", { exact: true }).count(), 0);
  }
  const terminalReads = githubReads;
  await githubPage.waitForTimeout(2500);
  assert.equal(githubReads, terminalReads, "connected account kept polling");
  await githubPage.reload();
  await githubPanel.getByText("Connected as alice-gh", { exact: true }).waitFor();
  await disconnectGitHub.click();
  await githubPanel.getByText("Not connected", { exact: true }).waitFor();
  await connectGitHub.click();
  await githubPanel.getByText("ABCD-EFGH", { exact: true }).waitFor();
  await disconnectGitHub.click();
  await githubPanel.getByText("Not connected", { exact: true }).waitFor();
  assert.equal(githubConnects, 5);
  assert.equal(githubDisconnects, 2);
  githubOffline = true;
  await githubPage.reload();
  await githubPanel.getByRole("alert").waitFor();
  githubOffline = false;
  await githubPanel.getByRole("button", { name: "Retry status", exact: true }).click();
  await githubPanel.getByText("Not connected", { exact: true }).waitFor();
  githubDisabled = true;
  const disabledStatus = githubPage.waitForResponse(response => new URL(response.url()).pathname === "/v1/github" && response.status() === 404);
  await githubPage.reload();
  await disabledStatus;
  assert.equal(await githubPanel.count(), 0);
  await githubPage.close();
  assert.equal(demoGitHubRequests, 0, "sample workshop called the GitHub connector");
});
