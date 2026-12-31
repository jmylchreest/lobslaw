// Files: opening one reads it, and archived reports stay out of the way.
import { expect } from "playwright/test";
import { assertNoBreadcrumb, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post }) => {
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const link = (name) => page.getByRole("link", { name, exact: true });
  await post("/v1/hearth/deliveries/support-report", { archived: true });
  await page.goto(origin);
  await link("Files").click();
  await page.getByRole("heading", { name: "Files", exact: true, level: 1 }).waitFor();
  // Opening in a new tab reads a file too, and focus stays in the list as it leaves Unread.
  {
    const filesContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block" });
    const filesPage = await filesContext.newPage();
    const notes = ["First", "Second", "Third"].map((name, i) => ({ id: `note-${i}`, kind: "update", title: `${name} note`, text: "", bot: "pip", team: "hollow", date: new Date(Date.now() - i * 1000).toISOString(), read: false, archived: false }));
    await filesContext.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), artifacts: [], deliveries: notes } });
    });
    await filesContext.route("**/v1/hearth/deliveries/*", route => {
      notes.find(note => route.request().url().endsWith(note.id)).read = true;
      return route.fulfill({ json: {} });
    });
    await filesPage.goto(origin + "/artifacts?show=unread");
    const card = name => filesPage.getByRole("main").getByRole("link", { name: new RegExp(`${name} note`) });
    // A file counts as read once its page is on screen.
    const newTab = async (name, open) => {
      const opening = filesContext.waitForEvent("page");
      await open();
      const tab = await opening;
      await tab.getByRole("heading", { name: `${name} note`, level: 1, exact: true }).waitFor();
      await expect.poll(() => notes.find(note => note.title === `${name} note`).read).toBe(true);
      await tab.close();
    };
    await newTab("First", () => card("First").click({ button: "middle" }));
    await expect(card("First")).toHaveCount(0);
    await card("Second").focus();
    await newTab("Second", () => filesPage.keyboard.press("ControlOrMeta+Enter"));
    await expect(card("Second")).toHaveCount(0);
    await expect(card("Third"), "focus was lost with the file that was read").toBeFocused();
    await newTab("Third", () => filesPage.keyboard.press("ControlOrMeta+Enter"));
    await filesPage.getByRole("status").getByText("Nothing unread.", { exact: true }).waitFor();
    await expect(filesPage.locator("#hearth-main"), "focus was lost with the last unread file").toBeFocused();
    await filesContext.close();
  }
  // Archiving hides the report from All and Unread, but keeps it.
  const shelved = page.getByRole("main").getByRole("link", { name: /What people keep asking us/ });
  const show = page.getByRole("group", { name: "Show", exact: true });
  await expect(shelved).toHaveCount(0);
  await show.getByRole("button", { name: /^Unread/ }).click();
  await page.waitForURL(url => url.searchParams.get("show") === "unread");
  await expect(show.getByRole("button", { name: /^Unread/ })).toHaveAttribute("aria-pressed", "true");
  await expect(show.getByRole("button", { name: "All", exact: true })).toHaveAttribute("aria-pressed", "false");
  await expect(shelved).toHaveCount(0);
  await show.getByRole("button", { name: "Archived", exact: true }).click();
  await page.getByLabel("Search files").fill("What people keep");
  await shelved.click();
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("What people keep asking us");
  await assertNoBreadcrumb(page, "A report");
  await expect(page.getByRole("banner").getByRole("link", { name: "Files", exact: true })).toHaveAttribute("aria-current", "true");
});
