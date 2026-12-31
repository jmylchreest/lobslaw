// The search and command bar, and asking a hob from it.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  // The ⌘K command bar: open it from anywhere in the Hearth, search the workspace, or hand a question to Bracken.
  {
    const commandContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC", colorScheme: "light" });
    const watched = async () => {
      const opened = await commandContext.newPage();
      return opened;
    };
    const searchesOf = target => {
      const sent = [];
      target.on("request", request => {
        const url = new URL(request.url());
        if (url.pathname === "/v1/hearth/search") sent.push(url.searchParams.get("q"));
      });
      return sent;
    };
    // A round trip after the fact, so any request the page started before it has been seen.
    const settled = target => target.evaluate(() => fetch("/v1/session").then(response => response.ok));
    const commandPage = await watched();
    const searches = searchesOf(commandPage);
    const bar = commandPage.getByRole("dialog", { name: "Search and commands", exact: true });
    const query = bar.getByRole("combobox", { name: "Search or ask anything", exact: true });
    const active = () => query.evaluate(el => document.getElementById(el.getAttribute("aria-activedescendant"))?.textContent);
    // The shortcut opens it with the query focused, showing places and actions until something is typed.
    await commandPage.goto(origin + "/artifacts");
    await commandPage.getByRole("heading", { name: "Files", exact: true, level: 1 }).waitFor();
    await commandPage.keyboard.press("ControlOrMeta+k");
    await bar.waitFor();
    assert.ok(await query.evaluate(el => el === document.activeElement), "the command bar did not focus its query");
    assert.deepEqual(await bar.getByRole("group").evaluateAll(groups => groups.map(group => group.getAttribute("aria-labelledby") && document.getElementById(group.getAttribute("aria-labelledby")).textContent)), ["Go to", "Actions"]);
    await assertHobAccessibility(commandPage, ".hb-command-bar");
    await commandPage.emulateMedia({ colorScheme: "dark" });
    await commandPage.locator('.hb[data-theme="dark"]').waitFor();
    await assertHobAccessibility(commandPage, ".hb-command-bar");
    await commandPage.emulateMedia({ colorScheme: "light" });
    await commandPage.locator('.hb[data-theme="light"]').waitFor();
    // Typing waits for a pause before searching, finds the sample report first, and Enter opens it.
    await query.pressSequentially("keep asking", { delay: 30 });
    const report = bar.getByRole("option", { name: /What people keep asking us/ }).first();
    await report.waitFor();
    await bar.getByRole("status").filter({ hasText: /^\d+ results?$/ }).waitFor();
    assert.equal(await report.getAttribute("aria-selected"), "true");
    assert.equal(await query.getAttribute("aria-activedescendant"), await report.getAttribute("id"));
    assert.deepEqual(searches, ["keep asking"], "typing searched before the pause, or more than once");
    await commandPage.keyboard.press("Enter");
    await commandPage.waitForURL(/\/artifacts\/support-report(\?version=\d+)?$/);
    await commandPage.getByRole("heading", { name: "What people keep asking us", exact: true }).waitFor();
    await bar.waitFor({ state: "detached" });
    // Arrow keys wrap through the options, and Escape hands focus back to the header's jump field.
    await commandPage.goto(origin + "/artifacts");
    const trigger = commandPage.getByRole("banner").getByRole("button", { name: "Jump to job, hob or file", exact: true });
    assert.match(await trigger.getAttribute("title"), /^Jump to job, hob or file \((⌘K|Ctrl K)\)$/);
    await trigger.click();
    await query.fill("f");
    await bar.getByRole("option", { name: "Files", exact: true }).waitFor();
    await commandPage.keyboard.press("ArrowUp");
    assert.equal(await active(), "Ask Bracken: f");
    await commandPage.keyboard.press("ArrowDown");
    assert.equal(await active(), "Files");
    await commandPage.keyboard.press("Escape");
    await bar.waitFor({ state: "detached" });
    assert.ok(await trigger.evaluate(el => el === document.activeElement), "focus did not return to the jump field");
    // Asking Bracken puts the question in its chat's composer and sends nothing.
    const turns = [];
    commandPage.on("request", request => { if (request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns") turns.push(request.url()); });
    await commandPage.goto(origin + "/schedules");
    await commandPage.getByRole("heading", { name: "The week ahead", level: 1, exact: true }).waitFor();
    await commandPage.keyboard.press("ControlOrMeta+k");
    await query.fill("what changed overnight?");
    await commandPage.keyboard.press("End");
    const ask = bar.getByRole("option", { name: "Ask Bracken: what changed overnight?", exact: true });
    assert.equal(await ask.getAttribute("aria-selected"), "true");
    await commandPage.keyboard.press("Enter");
    await commandPage.waitForURL(origin + "/bots/bracken");
    await expect(commandPage.getByRole("textbox", { name: "Message" })).toHaveValue("what changed overnight?");
    assert.ok(await settled(commandPage));
    assert.deepEqual(turns, [], "asking Bracken sent the question");
    // Choosing Ask with Enter must not send from the composer, held or tapped twice, whether the bar opened from the composer or the header.
    const composer = commandPage.getByRole("textbox", { name: "Message" });
    const composerFocused = () => composer.evaluate(el => el === document.activeElement && el.selectionStart === el.value.length);
    for (const [opener, enter] of [["composer", "held"], ["header", "held"], ["composer", "tapped twice"], ["header", "tapped twice"]]) {
      const text = `deploy everything now, from the ${opener}, Enter ${enter}`;
      await composer.fill("");
      if (opener === "composer") {
        await composer.click();
        await commandPage.keyboard.press("ControlOrMeta+k");
      } else {
        await trigger.click();
      }
      await query.fill(text);
      await commandPage.keyboard.press("End");
      assert.equal(await bar.getByRole("option", { name: `Ask Bracken: ${text}`, exact: true }).getAttribute("aria-selected"), "true");
      if (enter === "held") {
        // The first keydown answers Ask and closes the bar; the next ones repeat, and focus reaches the composer only on release.
        await commandPage.keyboard.down("Enter");
        await bar.waitFor({ state: "detached" });
        await commandPage.keyboard.down("Enter");
        await commandPage.keyboard.down("Enter");
        assert.equal(await composerFocused(), false, `the composer took focus before Enter was released (${opener})`);
        await commandPage.keyboard.up("Enter");
      } else {
        // Two quick presses, 30 ms apart: the second lands in the composer just after Ask filled it.
        await commandPage.keyboard.type("\n\n", { delay: 30 });
        await bar.waitFor({ state: "detached" });
      }
      await expect.poll(composerFocused, { message: `focus did not reach the composer (${opener}, Enter ${enter})` }).toBe(true);
      assert.ok(await settled(commandPage));
      assert.deepEqual(turns, [], `Enter ${enter} after Ask sent the question (${opener})`);
      await expect(composer).toHaveValue(text);
    }
    // Control: after another key, a deliberate Enter in the composer does send, so the checks above would have seen one.
    const sent = commandPage.waitForRequest(request => request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns");
    await commandPage.keyboard.press("End");
    await commandPage.keyboard.press("Enter");
    const { id: sentTurnId } = (await sent).postDataJSON();
    assert.equal(turns.length, 1);

    // Timers are faked here, so the absence of a search is checked after time has moved on, not after a pause.
    const limited = await watched();
    await limited.clock.install();
    const limitedSearches = searchesOf(limited);
    const limitedBar = limited.getByRole("dialog", { name: "Search and commands", exact: true });
    const limitedQuery = limitedBar.getByRole("combobox", { name: "Search or ask anything", exact: true });
    await limited.goto(origin + "/artifacts");
    await limited.getByRole("heading", { name: "Files", exact: true, level: 1 }).waitFor();
    await limited.keyboard.press("ControlOrMeta+k");
    // One letter matches places and hobs only; it never asks the server.
    await limitedQuery.fill("f");
    await limitedBar.getByRole("option", { name: "Files", exact: true }).waitFor();
    await limited.clock.fastForward(5_000);
    assert.ok(await settled(limited));
    assert.deepEqual(limitedSearches, [], "a one-letter query searched the workspace");
    // Rate-limited: the last results stay, with no error and no retry.
    await limitedQuery.fill("keep asking");
    await limited.clock.fastForward(1_000);
    const kept = limitedBar.getByRole("option", { name: /What people keep asking us/ }).first();
    await kept.waitFor();
    const searchSource = url => url.pathname === "/v1/hearth/search";
    await limited.route(searchSource, route => route.fulfill({ status: 429, json: { error: "too many searches" } }));
    const refused = limited.waitForResponse(response => searchSource(new URL(response.url())) && response.status() === 429);
    await limitedQuery.fill("keep asking us");
    await limited.clock.fastForward(1_000);
    await refused;
    await limitedBar.getByText("Searching your workspace…", { exact: true }).waitFor({ state: "detached" });
    await kept.waitFor();
    assert.equal(await limitedBar.getByText("Search is unavailable right now", { exact: true }).count(), 0, "a rate-limited search showed an error");
    await limited.clock.fastForward(60_000);
    assert.ok(await settled(limited));
    assert.deepEqual(limitedSearches, ["keep asking", "keep asking us"], "a rate-limited search was retried");
    await limited.unroute(searchSource);
    // The held-Enter page shares this sample conversation. Finish polling for this reply before the next page freezes time.
    await commandPage.locator(`[data-message-id="reply-${sentTurnId}"] .txt:not([aria-busy="true"])`).waitFor();
    await commandContext.close();
    // On a phone the bar fills the width, its rows and query are 44px tall, and nothing scrolls sideways.
    const phoneCommand = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, serviceWorkers: "block", timezoneId: "UTC", colorScheme: "light" });
    const phoneBar = await phoneCommand.newPage();
    await phoneBar.goto(origin + "/artifacts");
    await phoneBar.getByRole("heading", { name: "Files", exact: true, level: 1 }).waitFor();
    await phoneBar.keyboard.press("ControlOrMeta+k");
    const phoneDialog = phoneBar.getByRole("dialog", { name: "Search and commands", exact: true });
    await phoneDialog.waitFor();
    const phoneQuery = phoneDialog.getByRole("combobox", { name: "Search or ask anything", exact: true });
    await phoneQuery.fill("f");
    await phoneDialog.getByRole("option", { name: "Files", exact: true }).waitFor();
    const short = () => phoneDialog.locator('[role=option], [role=combobox]').evaluateAll(els => els.filter(el => el.getBoundingClientRect().height < 44).map(el => el.textContent || el.getAttribute("aria-label")));
    await expect.poll(short, { message: "command bar targets under 44px on a phone" }).toEqual([]);
    const box = await phoneDialog.boundingBox();
    assert.ok(box.x >= 0 && box.x + box.width <= 390, `the command bar spilled off a phone screen: ${JSON.stringify(box)}`);
    assert.equal(await phoneBar.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth), false, "the phone command bar scrolled sideways");
    await assertHobAccessibility(phoneBar, ".hb-command-bar");
    await phoneCommand.close();
  }

  // After Ask, the Enter hold runs from composer focus, a lone modifier keeps it, and the paused clock makes each gap exact.
  {
    const heldContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC", colorScheme: "light" });
    const heldPage = await heldContext.newPage();
    const turns = [];
    heldPage.on("request", request => { if (request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns") turns.push(request.url()); });
    const settled = () => heldPage.evaluate(() => fetch("/v1/session").then(response => response.ok));
    const bar = heldPage.getByRole("dialog", { name: "Search and commands", exact: true });
    const query = bar.getByRole("combobox", { name: "Search or ask anything", exact: true });
    const trigger = heldPage.getByRole("banner").getByRole("button", { name: "Jump to job, hob or file", exact: true });
    const composer = heldPage.getByRole("textbox", { name: "Message" });
    const composerFocused = () => composer.evaluate(el => el === document.activeElement && el.selectionStart === el.value.length);
    const sendable = heldPage.getByRole("button", { name: "Send", exact: true });
    await heldPage.clock.install();
    await heldPage.goto(origin + "/bots/bracken");
    await composer.waitFor();
    await heldPage.clock.pauseAt(await heldPage.evaluate(() => Date.now() + 1_000));
    for (const [opener, enter] of [["composer", "held"], ["header", "held"], ["composer", "after Shift"], ["header", "after Shift"]]) {
      const text = `deploy everything now, from the ${opener}, Enter ${enter}`;
      await composer.fill("");
      if (opener === "composer") {
        await composer.click();
        await heldPage.keyboard.press("ControlOrMeta+k");
      } else {
        await trigger.click();
      }
      await query.fill(text);
      await heldPage.keyboard.press("End");
      assert.equal(await bar.getByRole("option", { name: `Ask Bracken: ${text}`, exact: true }).getAttribute("aria-selected"), "true");
      if (enter === "held") {
        // The draft arrives on keydown but focus waits for the release, 450 ms on; a tap 80 ms after that is still held.
        await heldPage.keyboard.down("Enter");
        await bar.waitFor({ state: "detached" });
        await expect(composer).toHaveValue(text);
        await heldPage.clock.runFor(450);
        assert.equal(await composerFocused(), false, `the composer took focus before Enter was released (${opener})`);
        await heldPage.keyboard.up("Enter");
      } else {
        await heldPage.keyboard.press("Enter");
        await bar.waitFor({ state: "detached" });
      }
      await heldPage.clock.runFor(80);
      assert.ok(await composerFocused(), `focus did not reach the composer (${opener}, Enter ${enter})`);
      assert.ok(await sendable.isEnabled(), `the draft could not have been sent anyway (${opener}, Enter ${enter})`);
      if (enter === "after Shift") {
        // Shift alone says nothing about the draft, so the Enter after it is still inside the hold.
        await heldPage.keyboard.press("Shift");
        await heldPage.clock.runFor(80);
      }
      await heldPage.keyboard.press("Enter");
      assert.ok(await settled());
      assert.deepEqual(turns, [], `Enter ${enter} after Ask sent the question (${opener})`);
      await expect(composer).toHaveValue(text);
      assert.ok(await composerFocused(), `the composer lost focus (${opener}, Enter ${enter})`);
    }
    // Control: once the hold has run out, the same Enter sends, so the checks above would have seen a send.
    await heldPage.clock.runFor(500);
    const sent = heldPage.waitForRequest(request => request.method() === "POST" && new URL(request.url()).pathname === "/v1/chat-turns");
    await heldPage.keyboard.press("Enter");
    await sent;
    assert.equal(turns.length, 1);
    await heldContext.close();
  }
});
