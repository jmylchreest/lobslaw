// Home on a phone, at every size, with its house.
import assert from "node:assert/strict";
import { inflateSync } from "node:zlib";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertTapArea, workshop } from "./workshop.mjs";

// The headline and the sky follow the hour.
const evening = new Date();
evening.setUTCHours(19, 30, 0, 0);

// Red, green and blue of a one-pixel screenshot.
function pixel(png) {
  const data = [];
  for (let offset = 8; offset < png.length;) {
    const length = png.readUInt32BE(offset);
    if (png.toString("latin1", offset + 4, offset + 8) === "IDAT") data.push(png.subarray(offset + 8, offset + 8 + length));
    offset += length + 12;
  }
  return [...inflateSync(Buffer.concat(data)).subarray(1, 4)];
}

await workshop(async ({ browser, origin, post, snapshot }) => {
  const newPage = async ({ width = 1440, height = 900, now = evening, ...options } = {}) => {
    const context = await browser.newContext({ viewport: { width, height }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    const page = await context.newPage();
    await page.clock.install({ time: now });
    return page;
  };
  const load = async page => {
    await page.goto(origin);
    await page.getByRole("status").getByText(/^Checked at/).waitFor();
  };
  const houseTop = page => page.evaluate(() => Math.round(document.querySelector(".hb-scenery > svg").getBoundingClientRect().top));
  const sideways = page => page.evaluate(() => document.documentElement.scrollWidth > innerWidth);

  for (const [request, title, bot] of [["fit-1", "Supplier price list", "hazel"], ["fit-2", "Support summary", "quill"]]) {
    await post("/v1/hearth/jobs", { request, title, outcome: "Check it [sample approval]", bot, team: "hollow", context: "", formats: [] });
  }
  await expect.poll(async () => (await snapshot()).jobs.filter(job => job.state === "waiting").length, { timeout: 30_000 }).toBe(3);

  // A phone shows one request at a time. Later goes round them.
  {
    const phone = await newPage({ width: 390, height: 844, hasTouch: true, isMobile: true });
    await load(phone);
    const main = phone.getByRole("main"), sections = phone.getByRole("navigation", { name: "Sections", exact: true });
    const request = main.getByRole("article"), what = request.getByText(/^Read-only, for /);
    const later = request.getByRole("button", { name: "Later", exact: true });
    await expect(request).toHaveCount(1);
    await expect(phone.getByRole("complementary", { name: "Chat", exact: true })).toHaveCount(0);
    await expect(main.getByRole("link", { name: /requests$/ })).toHaveCount(0);
    for (const name of ["Approve once", "Deny", "Ask why", "Later"]) await assertTapArea(name, request.getByRole("button", { name, exact: true }));
    await assertTapArea("Catch me up", main.getByRole("button", { name: "Catch me up", exact: true }));
    await assertTapArea("How to connect", main.getByRole("link", { name: /^How to connect/ }));
    const seen = [];
    for (let press = 0; press < 3; press++) {
      seen.push(await what.textContent());
      await later.click();
      await expect(what).not.toHaveText(seen.at(-1));
      await expect(later, "Later lost focus").toBeFocused();
    }
    assert.equal(new Set(seen).size, 3, `Later skipped a request: ${seen}`);
    await expect(what).toHaveText(seen[0]);

    // The house keeps its place while the page scrolls and reads again.
    const before = await houseTop(phone);
    assert.ok(await phone.evaluate(() => { const root = document.getElementById("root"); root.scrollTop = 200; return root.scrollTop > 50; }), "the page did not scroll");
    for (let read = 0; read < 3; read++) {
      const answered = phone.waitForResponse(response => new URL(response.url()).pathname === "/v1/hearth");
      await phone.clock.runFor(2500);
      await answered;
    }
    await phone.setViewportSize({ width: 390, height: 843 });
    await phone.waitForTimeout(400);
    const after = await houseTop(phone);
    assert.ok(Math.abs(after - before) <= 2, `scrolling moved the house from ${before} to ${after}`);

    // The message box adds its words to the lead's draft.
    const words = main.getByRole("textbox", { name: "Message Bracken", exact: true }), composer = main.getByRole("textbox", { name: "Message", exact: true });
    await words.fill("What is left today?");
    await main.getByRole("button", { name: "Open in chat", exact: true }).click();
    await phone.waitForURL(origin + "/bots/bracken");
    await expect(composer).toHaveValue("What is left today?");
    await expect(composer).toBeFocused();
    await sections.getByRole("link", { name: "Home", exact: true }).click();
    await words.fill("And tomorrow?");
    await phone.keyboard.press("Enter");
    await expect(composer).toHaveValue("What is left today?\nAnd tomorrow?");
    await phone.context().close();
  }

  // Home has no header on a phone, so More changes the workshop.
  {
    const phone = await newPage({ width: 390, height: 844, hasTouch: true, isMobile: true });
    const changed = change => async route => {
      const response = await route.fetch();
      await route.fulfill({ response, json: change(await response.json()) });
    };
    await phone.route(url => url.pathname === "/v1/groups", changed(body => ({ groups: [...body.groups, { id: "other", name: "Other workshop", bots: 1, revision: 1 }] })));
    await phone.route(url => url.pathname === "/v1/bots", changed(body => ({ bots: body.bots.map(bot => bot.id === "quill" ? { ...bot, group_id: "other" } : bot) })));
    await load(phone);
    const switcher = phone.getByRole("combobox", { name: "Workshop", exact: true });
    await expect(switcher).toBeHidden();
    await phone.getByRole("button", { name: "More", exact: true }).click();
    await phone.getByRole("dialog", { name: "More", exact: true }).getByRole("combobox", { name: "Workshop", exact: true }).selectOption("other");
    await phone.keyboard.press("Escape");
    await expect(phone.getByRole("textbox", { name: "Message Quill", exact: true })).toBeVisible();
    await expect(phone.getByRole("article"), "the first workshop's requests stayed").toHaveCount(0);
    await expect(phone.getByRole("link", { name: "What people keep asking us", exact: true })).toHaveCount(0);
    await phone.goto(origin + "/artifacts");
    await expect(phone.getByRole("banner").getByRole("combobox", { name: "Workshop", exact: true })).toBeVisible();
    await phone.context().close();
  }

  // Text and focus hold up in both themes at three sizes.
  for (const colorScheme of ["light", "dark"]) {
    const page = await newPage({ colorScheme });
    for (const [width, height] of [[1440, 900], [1024, 768], [390, 844]]) {
      await page.setViewportSize({ width, height });
      await load(page);
      await page.locator(`.hb[data-theme="${colorScheme}"]`).waitFor();
      await assertHobAccessibility(page);
    }
    await page.context().close();
  }

  const page = await newPage();
  // The house stands on the cards with its door clear.
  for (const [width, height] of [[320, 700], [390, 844], [768, 1024], [1024, 768], [1180, 800], [1440, 900], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    await load(page);
    await expect.poll(() => page.evaluate(() => {
      const picture = document.querySelector(".hb-scenery > svg").getBoundingClientRect(), scale = picture.width / 1440;
      const door = { left: picture.left + 994 * scale, right: picture.left + 1030 * scale, bottom: picture.top + 656 * scale };
      const card = document.querySelector("main :is(article, section)").getBoundingClientRect();
      const chat = document.querySelector(".hb-chat-panel")?.getBoundingClientRect();
      return { covered: door.bottom > card.top + 1, floating: card.top - door.bottom > 60, offside: door.left < (chat?.right ?? 0) || door.right > innerWidth };
    }), { message: `the house at ${width}px` }).toEqual({ covered: false, floating: false, offside: false });
    assert.equal(await sideways(page), false, `Home scrolls sideways at ${width}px`);
    await expect(page.getByRole("heading", { level: 1 })).toHaveCount(1);
  }

  // The picture's top edge never shows.
  for (const [width, height] of [[2560, 1440], [720, 450], [1440, 1600]]) {
    await page.setViewportSize({ width, height });
    await load(page);
    await page.waitForTimeout(400);
    const top = await houseTop(page);
    assert.ok(top <= 0, `the picture starts ${top}px down at ${width}×${height}`);
  }

  // The sky behind the headline has no edge.
  await page.setViewportSize({ width: 1440, height: 900 });
  await load(page);
  const words = page.locator(".hb-page-head > div").first();
  await page.evaluate(() => {
    document.querySelector(".hb-scenery").style.visibility = "hidden";
    for (const el of [document.body, document.querySelector(".hb")]) el.style.background = "#fff";
  });
  const box = await words.boundingBox();
  const shade = async x => pixel(await page.screenshot({ clip: { x, y: box.y + box.height / 2, width: 1, height: 1 } }));
  const inside = await shade(box.x + box.width - 3), outside = await shade(box.x + box.width + 3);
  assert.ok(inside.some(value => value < 200), `no sky was found behind the headline: ${inside}`);
  assert.ok(inside.every((value, i) => Math.abs(value - outside[i]) <= 4), `the sky behind the headline has an edge: ${inside} to ${outside}`);
  await page.context().close();

  // Nor does it cover the note above the headline.
  const noted = await newPage({ width: 390, height: 844 });
  await noted.route(url => url.pathname === "/v1/task-approvals", route => route.fulfill({ status: 503, json: { error: "Away" } }));
  await noted.goto(origin);
  const note = noted.getByText(/^Some records did not load/);
  await note.waitFor();
  const { x, y, width, height } = await note.boundingBox();
  const corner = async () => pixel(await noted.screenshot({ clip: { x: x + width - 40, y: y + height - 4, width: 1, height: 1 } }));
  const shown = await corner();
  await noted.locator(".hb-page-head > div").first().evaluate(el => { el.style.boxShadow = "none"; });
  assert.deepEqual(shown, await corner(), "the sky behind the headline covers the note");
  await noted.context().close();
});
