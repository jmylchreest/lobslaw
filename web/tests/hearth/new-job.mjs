// The New job dialog: it starts a job once, keeps its text and can be scheduled instead.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  // New job starts a job once however often Start now is pressed, keeps the text when that fails, and can be scheduled instead.
  for (const [width, height] of [[1440, 900], [390, 844]]) {
    const jobContext = await browser.newContext({ viewport: { width, height }, serviceWorkers: "block", timezoneId: "UTC" });
    const jobPage = await jobContext.newPage();
    const posts = [];
    let reply = "refused";
    await jobPage.route("**/v1/hearth/jobs", async route => {
      posts.push(route.request().postDataJSON());
      if (reply === "refused") return route.fulfill({ status: 500, json: { error: "The workshop is busy" } });
      if (reply === "sent") return route.continue();
      // Lost: the server starts the job, but its reply never arrives.
      await route.fetch();
      await route.abort();
    });
    await jobPage.goto(origin + "/hobs");
    await jobPage.getByRole("button", { name: "Give Pip a job", exact: true }).click();
    const dialog = jobPage.getByRole("dialog", { name: "New job", exact: true });
    const text = dialog.getByRole("textbox", { name: "What needs doing?", exact: true }), start = dialog.getByRole("button", { name: "Start now", exact: true });
    const pip = dialog.getByRole("radio", { name: /^Pip/ });
    await expect(text).toBeFocused();
    await expect(pip).toBeChecked();
    await expect(start).toBeDisabled();
    await text.fill("Tidy the reading list\nKeep the newest ten");
    // Measured once it has finished sliding in.
    await dialog.evaluate(el => Promise.all(el.getAnimations().map(animation => animation.finished)));
    const box = await dialog.boundingBox();
    assert.ok(box.x >= 0 && box.x + box.width <= width && box.y >= 0 && box.y + box.height <= height, `New job does not fit at ${width}px: ${JSON.stringify(box)}`);
    await assertHobAccessibility(jobPage, ".hb-new-job");
    await start.click();
    await expect(dialog.getByRole("alert")).toContainText("The workshop is busy");
    await expect(text).toHaveValue("Tidy the reading list\nKeep the newest ten");
    await expect(pip).toBeChecked();
    reply = "lost";
    await start.click();
    await expect.poll(() => posts.length).toBe(2);
    await expect(dialog.getByRole("alert")).toBeVisible();
    // Closing and reopening New job must not start it again.
    await jobPage.keyboard.press("Escape");
    // It is hidden first and leaves the page just after.
    await expect(jobPage.locator(".hb-new-job")).toHaveCount(0);
    await jobPage.keyboard.press("Control+k");
    await jobPage.getByRole("combobox", { name: "Search or ask anything", exact: true }).fill("new job");
    await expect(jobPage.getByRole("option", { name: "New job", exact: true })).toHaveAttribute("aria-selected", "true");
    await jobPage.keyboard.press("Enter");
    await expect(text).toHaveValue("Tidy the reading list\nKeep the newest ten");
    await expect(pip).toBeChecked();
    // Another job refused in between does not make the first a new one.
    await text.fill("Tidy the reading list");
    reply = "refused";
    await start.click();
    await expect.poll(() => posts.length).toBe(3);
    await text.fill("Tidy the reading list\nKeep the newest ten");
    reply = "sent";
    await start.dblclick();
    await jobPage.waitForURL(/\/threads\/[^/]+$/);
    await jobPage.getByRole("main").getByRole("heading", { name: "Tidy the reading list", level: 1, exact: true }).waitFor();
    assert.equal(posts.length, 4, "a double click started the job twice");
    assert.deepEqual([0, 1, 3].map(i => posts[i].request), Array(3).fill(posts[0].request), "a retry was sent as a different job");
    assert.notEqual(posts[2].request, posts[0].request, "a different job reused the first one's request");
    assert.equal(posts[3].bot, "pip");
    const { jobs } = await jobPage.evaluate(() => fetch("/v1/hearth").then(response => response.json()));
    assert.equal(jobs.filter(started => started.request === posts[0].request).length, 1, "a lost reply started the job twice");
    await jobPage.goto(origin + "/board");
    await jobPage.getByRole("main").getByRole("button", { name: "New job", exact: true }).click();
    await expect(text).toHaveValue("");
    await text.fill("Check the prices");
    await dialog.getByRole("button", { name: "Schedule for later", exact: true }).click();
    await jobPage.waitForURL(origin + "/schedules/new?cadence=once");
    await expect(jobPage.getByRole("textbox", { name: "The job", exact: true })).toHaveValue("Check the prices");
    assert.ok(await jobPage.getByRole("radio", { name: "Once", exact: true }).isChecked(), "Schedule for later did not choose Once");
    await jobContext.close();
  }
});
