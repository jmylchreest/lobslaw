// The chat panel beside a page: what it keeps, and late answers that leave the view and focus alone.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  // Chat beside a page. Late answers leave view and focus alone.
  {
    const chatPage = await browser.newPage({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC" });
    const panel = chatPage.getByRole("complementary", { name: "Chat", exact: true });
    const box = panel.getByRole("textbox", { name: "Message" });
    const hobName = panel.locator(".hb-chat-panel-name h2");
    const search = chatPage.getByRole("searchbox", { name: "Search files" });
    const sections = chatPage.getByRole("navigation", { name: "Sections" });
    // Holds the next post to a path until released.
    const hold = async path => {
      let release, seen, taken = false;
      const gate = new Promise(done => release = done), arrived = new Promise(done => seen = done);
      await chatPage.route(url => url.pathname === path, async route => {
        if (taken || route.request().method() !== "POST") return route.fallback();
        taken = true;
        seen();
        await gate;
        await route.fallback();
      });
      return { arrived, release };
    };

    await chatPage.goto(origin + "/artifacts");
    await panel.waitFor();
    assert.equal(await chatPage.locator("h1").count(), 1, "the panel added a second page heading");
    await box.fill("half written");
    await chatPage.locator('a[href^="/artifacts/support-report"]').first().click();
    await chatPage.getByRole("heading", { level: 1, name: "What people keep asking us" }).waitFor();
    await expect(hobName).toHaveText("Pip");
    await sections.getByRole("link", { name: "Files", exact: true }).click();
    await expect(hobName).toHaveText("Bracken");
    await expect(box).toHaveValue("half written");

    // Close, reload, reopen and the keys.
    await panel.getByRole("button", { name: "Close chat", exact: true }).click();
    const opener = chatPage.getByRole("button", { name: "Chat with Bracken", exact: true });
    await expect(opener).toBeFocused();
    await chatPage.reload();
    await opener.waitFor();
    assert.equal(await panel.count(), 0, "a closed panel came back after a reload");
    await chatPage.keyboard.press("Control+j");
    await expect(box).toBeFocused();
    await chatPage.keyboard.press("Control+j");
    await expect(opener).toBeFocused();
    await opener.click();
    await expect(box).toBeFocused();

    // Widen and back.
    await box.fill("still here");
    await panel.getByRole("button", { name: "Widen chat", exact: true }).click();
    await chatPage.waitForURL(origin + "/bots/bracken");
    const fullBox = chatPage.getByRole("textbox", { name: "Message" });
    await expect(fullBox).toHaveValue("still here");
    await expect(fullBox).toBeFocused();
    await chatPage.getByRole("button", { name: "Put chat back beside the page", exact: true }).click();
    await chatPage.waitForURL(origin + "/artifacts");
    await expect(panel.getByRole("button", { name: "Widen chat", exact: true })).toBeFocused();
    await expect(box).toHaveValue("still here");

    // A reply that finishes after the page changed shows once.
    const sent = "What time is it, from beside the page?";
    const turn = await hold("/v1/chat-turns");
    await box.fill(sent);
    await panel.getByRole("button", { name: "Send", exact: true }).click();
    await turn.arrived;
    await chatPage.locator('a[href^="/artifacts/support-report"]').first().click();
    await sections.getByRole("link", { name: "Files", exact: true }).click();
    await search.click();
    await chatPage.keyboard.type("abc");
    turn.release();
    await expect(panel.locator(".msg.me").filter({ hasText: sent })).toHaveCount(1);
    await expect(panel.getByRole("button", { name: "Send", exact: true })).toBeVisible({ timeout: 30000 });
    await expect(search).toBeFocused();
    await expect(box).toHaveValue("");

    // Each changes the screen while the send is held.
    for (const [name, change] of [
      ["another hob", () => panel.getByRole("button", { name: "Chat with Fern", exact: true }).click()],
      ["a closed panel", () => panel.getByRole("button", { name: "Close chat", exact: true }).click()],
    ]) {
      if (!await panel.count()) await chatPage.keyboard.press("Control+j");
      if (await hobName.textContent() !== "Bracken") await panel.getByRole("button", { name: "Chat with Bracken", exact: true }).click();
      const held = await hold("/v1/chat-turns");
      await box.fill(`Held for ${name}`);
      await panel.getByRole("button", { name: "Send", exact: true }).click();
      await held.arrived;
      await change();
      await search.fill("");
      await search.click();
      const shown = await panel.count() ? await hobName.textContent() : "closed";
      held.release();
      await chatPage.waitForTimeout(2500);
      assert.equal(await panel.count() ? await hobName.textContent() : "closed", shown, `a late reply changed ${name}`);
      await expect(search).toBeFocused();
    }

    // A question answered late takes neither the view nor focus.
    await chatPage.keyboard.press("Control+j");
    const question = { id: "chat-held", created_at: new Date().toISOString(), updated_at: new Date().toISOString(), state: "waiting", event: "needs_confirmation", message: "Read it", data: { promptId: "held-prompt", reason: "Read the notebook?" } };
    const asksBracken = url => url.pathname === "/v1/chat-turns" && url.searchParams.get("bot") === "bracken";
    await chatPage.route(asksBracken, route => route.fulfill({ json: { turn: question } }));
    await chatPage.route(url => url.pathname === "/v1/chat-turns/chat-held", route => route.fulfill({ json: question }));
    let answer;
    const answered = new Promise(done => answer = done);
    await chatPage.route(url => url.pathname.startsWith("/v1/prompts/"), async route => { await answered; await route.fulfill({ json: {} }); });
    await chatPage.reload();
    const approve = panel.getByRole("button", { name: "Approve: Read the notebook?" });
    await approve.waitFor();
    assert.equal(await approve.evaluate(el => el === document.activeElement), false, "a question beside the page pulled focus");
    await approve.click();
    await panel.getByRole("button", { name: "Chat with Fern", exact: true }).click();
    await search.click();
    answer();
    await chatPage.waitForTimeout(1000);
    await expect(search).toBeFocused();
    await expect(hobName).toHaveText("Fern");

    // Narrower than the panel needs, the button goes to the full chat.
    await chatPage.setViewportSize({ width: 1024, height: 800 });
    await expect(panel).toHaveCount(0);
    await chatPage.getByRole("link", { name: "Chat with Fern", exact: true }).click();
    await chatPage.waitForURL(origin + "/bots/fern");
    assert.equal(await chatPage.getByRole("button", { name: "Put chat back beside the page" }).count(), 0);
    await chatPage.close();
  }

  // Twice the text size still leaves Send whole.
  {
    const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    await page.goto(origin + "/");
    const panel = page.locator(".hb-chat-panel"), send = panel.getByRole("button", { name: "Send", exact: true });
    await send.waitFor();
    await panel.locator(".composer-tools").evaluate(el => { for (const each of el.querySelectorAll("*")) each.style.fontSize = `${parseFloat(getComputedStyle(each).fontSize) * 2}px`; });
    const [button, box] = [await send.boundingBox(), await panel.locator(".composer-in").boundingBox()];
    assert.ok(button.x >= box.x && button.x + button.width <= box.x + box.width, `Send ends ${button.x + button.width - box.x - box.width}px past its box`);
    await page.close();
  }
});
