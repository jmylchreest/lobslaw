import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { rmSync } from "node:fs";
import { mkdtemp } from "node:fs/promises";
import { createServer } from "node:net";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { expect } from "playwright/test";

const fromRepo = path => fileURLToPath(new URL(`../../../${path}`, import.meta.url));

async function freePort() {
  const probe = createServer().listen(0, "127.0.0.1");
  await once(probe, "listening");
  const { port } = probe.address();
  probe.close();
  await once(probe, "close");
  return port;
}

// Runs the checks against a fresh workshop, then fails on any page error or blocked script.
export async function workshop(checks) {
  const listen = `127.0.0.1:${await freePort()}`, origin = `http://${listen}`;
  const data = await mkdtemp(join(process.env.HOB_FLOW_DATA ?? tmpdir(), "hob-flow-"));
  const server = spawn(process.env.HOB_PREVIEW_BIN || fromRepo("bin/hob-preview"), ["-listen", listen, "-data", data, "-assets", fromRepo("internal/gateway/ui/dist")], { stdio: "inherit" });
  // Runs however the script ends, Ctrl+C included.
  process.on("exit", () => {
    server.kill("SIGKILL");
    rmSync(data, { recursive: true, force: true, maxRetries: 5, retryDelay: 50 });
  });
  for (const signal of ["SIGINT", "SIGTERM"]) process.once(signal, () => process.exit(130));

  for (let attempt = 0; ; attempt++) {
    try { if ((await fetch(origin)).ok) break; } catch { /* booting */ }
    if (attempt > 90 || server.exitCode !== null) throw new Error("Hob preview did not start");
    await new Promise(r => setTimeout(r, 100));
  }
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN || undefined, args: ["--no-sandbox"] });
  const errors = [], cspViolations = [], watched = new WeakSet();
  // A late answer to a closed page is no fault.
  const letGo = async context => { for (const target of [context, ...context.pages()]) await target.unrouteAll({ behavior: "ignoreErrors" }); };
  const closeQuietly = (target, context) => {
    const close = target.close.bind(target);
    target.close = async options => { await letGo(context); await close(options); };
  };
  const watch = context => {
    if (watched.has(context)) return;
    watched.add(context);
    closeQuietly(context, context);
    context.on("weberror", e => errors.push(e.error().message));
    // The console's own policy must not block its own app.
    context.on("console", message => {
      if (message.text().includes("Content Security Policy")) cspViolations.push(`${message.page()?.url()}: ${message.text()}`);
    });
  };
  const openContext = browser.newContext.bind(browser), openPage = browser.newPage.bind(browser);
  browser.newContext = async options => { const context = await openContext(options); watch(context); return context; };
  browser.newPage = async options => { const page = await openPage(options); watch(page.context()); closeQuietly(page, page.context()); return page; };

  // Sends work straight to the workshop as its owner, to set up what a check needs.
  const post = async (path, body) => {
    const response = await fetch(origin + path, { method: "POST", headers: { "Content-Type": "application/json", Origin: origin }, body: JSON.stringify(body) });
    if (!response.ok) throw new Error(`${path}: ${response.status} ${await response.text()}`);
    return response.json();
  };
  const snapshot = async () => (await fetch(`${origin}/v1/hearth`)).json();

  // The sample is written on the first read.
  await snapshot();
  try {
    await checks({ browser, origin, post, snapshot });
    assert.deepEqual(errors, []);
    assert.deepEqual(cspViolations, []);
  } finally {
    await Promise.all(browser.contexts().map(letGo));
    await browser.close();
    if (server.exitCode === null) { const done = once(server, "exit"); server.kill(); await done; }
  }
}

// Checks the whole Hearth by default; a scope narrows it, for example to an open modal that leaves the rest inert.
export async function assertHobAccessibility(page, scope = ".hb") {
  await page.locator(scope).waitFor();
  await page.keyboard.press("Tab");
  const failures = await page.evaluate(async scope => {
    // Colours are only read once every fade has ended.
    const fades = () => document.querySelector(scope).getAnimations({ subtree: true })
      .filter(animation => animation.playState === "running" && animation.effect.getTiming().iterations !== Infinity);
    for (let running = fades(); running.length; running = fades()) await Promise.all(running.map(animation => animation.finished.catch(() => {})));
    const failures = [];
    const rgb = value => value.match(/[\d.]+/g).map(Number);
    const luminance = channels => channels.slice(0, 3).reduce((sum, channel, i) => {
      const c = channel / 255;
      return sum + [0.2126, 0.7152, 0.0722][i] * (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4);
    }, 0);
    const contrast = (a, b) => {
      const x = luminance(a), y = luminance(b);
      return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
    };
    const background = el => {
      const c = rgb(getComputedStyle(el).backgroundColor);
      if (c.length < 4 || c[3] === 1) return c;
      const parent = el.parentElement ? background(el.parentElement) : [255, 255, 255];
      return c.slice(0, 3).map((channel, i) => channel * c[3] + parent[i] * (1 - c[3]));
    };
    for (const el of document.querySelectorAll(`${scope} *`)) {
      if (!el.checkVisibility({ visibilityProperty: true }) || el.closest(".sr-only")) continue;
      const text = [...el.childNodes].filter(n => n.nodeType === Node.TEXT_NODE).map(n => n.textContent).join("").trim();
      if (!text) continue;
      const style = getComputedStyle(el), size = parseFloat(style.fontSize);
      const label = `${el.className}: ${text.slice(0, 45)}`;
      const eyebrow = size >= 11 && style.textTransform === "uppercase" && parseFloat(style.letterSpacing) > 0;
      if (size < 12 && !eyebrow) failures.push(`${label}: ${size}px`);
      const minimum = el.matches(".ev-dot") || size >= 24 || size >= 18.66 && Number(style.fontWeight) >= 700 ? 3 : 4.5;
      if (contrast(rgb(style.color), background(el)) < minimum) failures.push(`${label}: text contrast`);
      for (let parent = el; parent?.closest(".hb"); parent = parent.parentElement) {
        if (Number(getComputedStyle(parent).opacity) < 1) failures.push(`${label}: faded text`);
      }
    }
    for (const el of document.querySelectorAll(`${scope} :is(a[href], button, input:not([type="hidden"]), select, textarea, summary, [tabindex="0"]):not(:disabled)`)) {
      if (!el.checkVisibility({ visibilityProperty: true })) continue;
      el.focus();
      const style = getComputedStyle(el);
      if (!el.matches(":focus-visible") || style.outlineStyle === "none" || parseFloat(style.outlineWidth) < 2) {
        failures.push(`${el.className}: missing keyboard focus`);
      } else if (contrast(rgb(style.outlineColor), background(el.parentElement)) < 3) {
        failures.push(`${el.className}: focus contrast`);
      }
    }
    return failures;
  }, scope);
  assert.deepEqual(failures, [], `Hob accessibility at ${page.url()}${scope === ".hb" ? "" : ` in ${scope}`}`);
}

// Measures how far a tap still lands on the target from its centre, overhangs included, and needs 44px each way.
export async function assertTapArea(name, target) {
  await target.evaluate(el => el.scrollIntoView({ block: "center" }));
  const area = await target.evaluate(el => {
    const box = el.getBoundingClientRect(), x = box.x + box.width / 2, y = box.y + box.height / 2;
    const reach = (dx, dy) => { let step = 0; while (step < 40 && el.contains(document.elementFromPoint(x + dx * (step + 0.5), y + dy * (step + 0.5)))) step += 0.5; return step; };
    return { width: reach(-1, 0) + reach(1, 0), height: reach(0, -1) + reach(0, 1) };
  });
  assert.ok(area.width >= 44 && area.height >= 44, `${name} can be tapped across only ${area.width}×${area.height}px on a touch screen`);
}

// Counts what the desktop header and channel list show, and lists anything there or in the page that spills out, is covered or scrolls sideways.
export async function shellFit(page) {
  return page.evaluate(() => {
    const seen = {}, problems = [];
    const outside = (box, bounds) => box.left < bounds.left - 0.5 || box.right > bounds.right + 0.5 || box.top < bounds.top - 0.5 || box.bottom > bounds.bottom + 0.5;
    const regions = {
      header: [".hb-header", { brand: ".hb-wordmark", workshop: ".hb-brand .hb-workshop", tabs: ".hb-tabs a", counts: ".hb-tab-count", search: ".hb-search", account: ".hb-account-toggle" }],
      channels: [".hb-channels", { hobs: ".hb-channel-group > a:not(.hb-channel-link)", requests: ".hb-channel-group .hb-count", threads: ".hb-thread-group a" }],
    };
    for (const [region, [root, parts]] of Object.entries(regions)) {
      const container = document.querySelector(root);
      if (!container) continue;
      const bounds = container.getBoundingClientRect();
      if (bounds.left < -0.5 || bounds.right > innerWidth + 0.5) problems.push(`the ${region} is wider than the window`);
      for (const [part, selector] of Object.entries(parts)) {
        const shown = [...container.querySelectorAll(selector)].filter(el => el.checkVisibility());
        seen[part] = shown.length;
        for (const el of shown) {
          const box = el.getBoundingClientRect(), name = `${part} "${el.textContent.trim()}"`;
          if (outside(box, bounds)) problems.push(`${name} spills out of the ${region}`);
          if (outside(box, el.parentElement.getBoundingClientRect()) && getComputedStyle(el.parentElement).overflow !== "visible") problems.push(`${name} is clipped by its container`);
          if (!el.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2))) problems.push(`${name} is covered at its centre`);
        }
      }
    }
    // Page content may scroll inside its own scroller, but must not be cut off at the edge of main, which clips sideways overflow.
    const main = document.querySelector("main"), mainBox = main.getBoundingClientRect();
    const scrolled = el => { for (let up = el.parentElement; up && up !== main; up = up.parentElement) if (/auto|scroll/.test(getComputedStyle(up).overflowX)) return true; return false; };
    let checked = 0;
    for (const el of main.querySelectorAll("*")) {
      if (!el.checkVisibility({ visibilityProperty: true })) continue;
      const box = el.getBoundingClientRect();
      if (box.width <= 1 || box.height <= 1 || scrolled(el)) continue;
      checked++;
      if (box.left < mainBox.left - 0.5 || box.right > mainBox.right + 0.5) problems.push(`${el.tagName.toLowerCase()} "${el.textContent.trim().slice(0, 40)}" spills out of the page`);
    }
    if (document.documentElement.scrollWidth > document.documentElement.clientWidth) problems.push("the page scrolls sideways");
    return { seen, checked, problems };
  });
}

// Desktop reaches Settings through the account menu in the header.
export async function openSettings(page) {
  await page.locator(".hb-header .hb-account").getByRole("button", { name: /account menu$/ }).click();
  await page.locator(".hb-account-menu").getByRole("link", { name: "Settings", exact: true }).click();
}

// Top-level pages are reached from the header, so they carry no breadcrumb; their sub-pages keep one.
export const assertNoBreadcrumb = async (page, section) =>
  assert.equal(await page.locator('nav[aria-label="Breadcrumb"]').count(), 0, `${section} shows a breadcrumb`);

// Pip delivers a report and its revision, then asks to open the notebook for another job.
export async function pipsWork({ post, snapshot }) {
  const asPip = { bot: "pip", team: "hollow", context: "" };
  const report = await post("/v1/hearth/jobs", { ...asPip, request: "inbox-reading", title: "Inbox reading check", outcome: "Summarise the reading pane", formats: ["pdf", "csv"] });
  const reportVersions = () => snapshot().then(s => s.artifacts?.find(a => a.id === report.id)?.versions.length ?? 0);
  await expect.poll(reportVersions, { timeout: 30_000, message: "Pip's report was not delivered" }).toBe(1);
  // A revision comes back as two ## headings, which the reading pane numbers.
  await post(`/v1/hearth/artifacts/${encodeURIComponent(report.id)}`, { action: "revise", version: 1, expected: 0, text: "Number the findings" });
  await expect.poll(reportVersions, { timeout: 30_000, message: "Pip's revision was not delivered" }).toBe(2);
  const deliveries = (await snapshot()).deliveries.filter(d => d.artifact === report.id).sort((a, b) => a.version - b.version);
  assert.deepEqual(deliveries.map(d => d.version), [1, 2]);
  const request = await post("/v1/hearth/jobs", { ...asPip, request: "inbox-request", title: "Inbox notebook check", outcome: "Check the inbox source [sample approval]", formats: [] });
  return { report, request, deliveries };
}

// Gives the Board several cards in Needs you and Finished.
export async function fillBoard({ post, snapshot }) {
  const jobs = [];
  for (const title of ["Reading list", "Notes from the last three supplier calls, with prices", "Orchard notebook", "Support themes this month", "Tariffs", "Weekly review"]) {
    jobs.push(await post("/v1/hearth/jobs", { request: `board-${jobs.length}`, title, outcome: "Check the notebook [sample approval]", bot: "fern", team: "hollow", context: "", formats: [] }));
  }
  const states = async () => (await snapshot()).jobs.filter(job => jobs.some(({ id }) => id === job.id)).map(job => job.state);
  await expect.poll(states, { timeout: 30_000 }).toEqual(jobs.map(() => "waiting"));
  for (const { id } of jobs.slice(3)) await post(`/v1/hearth/jobs/${id}`, { action: "deny" });
}
