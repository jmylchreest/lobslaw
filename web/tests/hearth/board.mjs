// The Board: columns, filters, keyboard and the chat dock.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, fillBoard, shellFit, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post, snapshot }) => {
  await fillBoard({ post, snapshot });
  // The Board: jobs in three counted columns with time and hob filters, every card reachable by keyboard, and a ⌘J chat dock that opens a card's thread and replies in it.
  {
    const boardContext = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC" });
    const boardPage = await boardContext.newPage();
    const turns = [], decided = [];
    boardPage.on("request", request => {
      const path = new URL(request.url()).pathname;
      if (request.method() === "POST" && path === "/v1/chat-turns") turns.push(request.postDataJSON());
      if (request.method() === "POST" && /^\/v1\/hearth\/jobs\/[^/]+$/.test(path)) decided.push(path);
    });
    const snapshot = () => boardPage.evaluate(() => fetch("/v1/hearth").then(response => response.json()));
    await boardPage.goto(origin + "/board");
    const main = boardPage.getByRole("main");
    await main.getByRole("heading", { name: "Board", level: 1, exact: true }).waitFor();
    const sections = boardPage.getByRole("navigation", { name: "Sections", exact: true });
    await expect(sections.getByRole("link", { name: "Board", exact: true })).toHaveAttribute("aria-current", "page");
    assert.equal(await boardPage.locator(".hb-channels").count(), 0, "the Board shows the channel list");
    const job = await boardPage.evaluate(() => fetch("/v1/hearth/jobs", { method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ request: "board-sample", title: "Board notebook check", outcome: "Check the board source [sample approval]", bot: "fern", team: "hollow", context: "", formats: [] }) }).then(r => r.ok ? r.json() : undefined));
    assert.ok(job?.id, "could not give Fern a job");
    const column = name => main.locator(".hb-board-column").filter({ has: boardPage.getByRole("heading", { name: new RegExp(`^${name}, \\d+$`), level: 2 }) });
    const card = column("Needs you").getByRole("article", { name: "Board notebook check", exact: true });
    await card.waitFor({ timeout: 30_000 });
    const number = (await snapshot()).jobs.find(j => j.id === job.id).number;
    assert.ok(number > 0, "the job has no server number");
    await expect(card.locator(".hb-board-id")).toHaveText(`HOB-${number}`);
    await expect(card.getByText("Permission", { exact: true })).toBeVisible();
    await expect(card.getByText("Fern wants to open Sample notebook.", { exact: true })).toBeVisible();
    // Each column's count is its number of cards, and an empty column says so.
    for (const name of ["Needs you", "In progress", "Finished"]) {
      const cards = await column(name).getByRole("article").count();
      await expect(column(name).getByRole("heading", { level: 2 }), `the ${name} count is not its card count`).toHaveAccessibleName(`${name}, ${cards}`);
      await expect(column(name).locator(".hb-board-count")).toHaveText(String(cards));
      if (!cards) await column(name).locator(".hb-board-empty").waitFor();
    }
    // Keyboard: Tab from New job reaches every card in reading order.
    const cardIds = await main.locator(".hb-board-title button").evaluateAll(buttons => buttons.map(button => button.dataset.thread));
    assert.ok(cardIds.includes(job.id));
    await main.getByRole("button", { name: "New job", exact: true }).focus();
    const reached = [];
    for (const _ of cardIds) {
      await boardPage.keyboard.press("Tab");
      reached.push(await boardPage.evaluate(() => document.activeElement?.dataset.thread));
    }
    assert.deepEqual(reached, cardIds, "Tab did not reach every card");
    // Enter on the card opens its thread in the dock, with focus in the composer and the card marked open.
    const open = card.getByRole("button", { name: "Board notebook check", exact: true });
    await open.focus();
    await boardPage.keyboard.press("Enter");
    await boardPage.waitForURL(`${origin}/board?job=${encodeURIComponent(job.id)}`);
    const dock = boardPage.getByRole("complementary", { name: "Chat", exact: true });
    const toggle = boardPage.locator(".hb-header").getByRole("button", { name: /^Chat/ });
    await expect(toggle).toHaveAttribute("aria-pressed", "true");
    await expect(toggle).toHaveAttribute("aria-keyshortcuts", "Meta+J Control+J");
    const box = dock.getByRole("textbox", { name: "Message Fern about this job", exact: true });
    await expect(box).toBeFocused();
    await expect(open).toHaveAttribute("aria-current", "true");
    await expect(card.getByText("Discussing in chat", { exact: true })).toBeVisible();
    await expect(dock.locator(".hb-dock-head .hb-thread-id")).toHaveText(`HOB-${number}`);
    await expect(dock.getByRole("link", { name: "Open job", exact: true })).toHaveAttribute("href", `/threads/${job.id}`);
    await dock.getByRole("region", { name: "Fern wants to open Sample notebook", exact: true }).waitFor();
    await expect(dock.locator(".thread-in .msg.me").first()).toContainText("Check the board source");
    // The dock sits beside the columns at its 400px width rather than over them.
    const [boardBox, dockBox] = [await main.locator(".hb-board").boundingBox(), await dock.boundingBox()];
    assert.ok(Math.abs(dockBox.width - 400) <= 1 && boardBox.x + boardBox.width <= dockBox.x + 0.5, `the dock is ${dockBox.width}px wide at ${dockBox.x}, the Board ends at ${boardBox.x + boardBox.width}`);
    // A reply goes to Fern with the job attached and Fern's answer lands in the dock; nothing is decided.
    await box.fill("Which notebook pages?");
    await dock.getByRole("button", { name: "Send", exact: true }).click();
    await expect.poll(() => turns.length, { message: "the reply was not sent" }).toBe(1);
    assert.deepEqual([turns[0].bot, turns[0].message, turns[0].job], ["fern", "Which notebook pages?", job.id]);
    // The scripted answer depends on Fern's earlier talk, so the check is that an answer follows the message.
    await expect.poll(() => dock.locator(".thread-in .col > *").evaluateAll(entries => entries.slice(-2).map(entry => entry.matches(".msg.me") ? `me:${entry.querySelector(".txt")?.textContent}` : entry.matches(".msg:not(.hb-request)") && !entry.hasAttribute("aria-busy") ? "hob" : "other")),
      { timeout: 30_000, message: "Fern's answer did not follow the reply in the dock" }).toEqual(["me:Which notebook pages?", "hob"]);
    await dock.locator(".composer-hint").filter({ hasText: /^Enter to send/ }).waitFor({ timeout: 30_000 });
    await assertHobAccessibility(boardPage);
    // ⌘J closes the dock and returns focus to the card; ⌘J opens it again on the same card; Escape closes it.
    await box.focus();
    await boardPage.keyboard.press("Control+j");
    await dock.waitFor({ state: "detached" });
    await expect(open).toBeFocused();
    await expect(toggle).toHaveAttribute("aria-pressed", "false");
    await boardPage.keyboard.press("Control+j");
    await expect(box).toBeFocused();
    await boardPage.keyboard.press("Escape");
    await dock.waitFor({ state: "detached" });
    await expect(open).toBeFocused();
    // The header toggle and the dock's Close do the same.
    await toggle.click();
    await dock.getByRole("button", { name: "Close chat", exact: true }).click();
    await dock.waitFor({ state: "detached" });
    await expect(open).toBeFocused();
    // The time filter is a menu worked by keyboard; All keeps the card, and the hob filter hides another hob's work.
    const time = main.getByRole("button", { name: "Time: This week", exact: true });
    await expect(time).toHaveAttribute("aria-haspopup", "menu");
    await time.focus();
    await boardPage.keyboard.press("Enter");
    const timeMenu = main.getByRole("menu", { name: "Time", exact: true });
    await expect(timeMenu.getByRole("menuitemradio", { name: "This week", exact: true })).toBeFocused();
    await boardPage.keyboard.press("ArrowDown");
    await expect(timeMenu.getByRole("menuitemradio", { name: "All", exact: true })).toBeFocused();
    await boardPage.keyboard.press("Enter");
    await timeMenu.waitFor({ state: "detached" });
    await expect(main.getByRole("button", { name: "Time: All", exact: true })).toBeFocused();
    await card.waitFor();
    await main.getByRole("button", { name: "Hob: All hobs", exact: true }).click();
    await main.getByRole("menu", { name: "Hob", exact: true }).getByRole("menuitemradio", { name: "Pip", exact: true }).click();
    await expect(card).toHaveCount(0);
    await main.getByRole("button", { name: "Hob: Pip", exact: true }).click();
    await main.getByRole("menu", { name: "Hob", exact: true }).getByRole("menuitemradio", { name: "All hobs", exact: true }).click();
    await card.waitFor();
    assert.deepEqual(decided, [], "the Board decided a request");
    // The header keeps the toggle and every tab inside it from the narrowest desktop up, with the dock open.
    await toggle.click();
    for (const width of [661, 900, 1180, 1440]) {
      await boardPage.setViewportSize({ width, height: 900 });
      const { problems } = await shellFit(boardPage);
      assert.deepEqual(problems, [], `the Board overflowed at ${width}px with the dock open`);
      const toggleBox = await toggle.boundingBox(), header = await boardPage.locator(".hb-header").boundingBox();
      assert.ok(toggleBox && toggleBox.x + toggleBox.width <= header.x + header.width, `the dock toggle spills out of the header at ${width}px`);
    }
    await boardContext.close();
  }
});
