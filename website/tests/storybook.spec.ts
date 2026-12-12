import { test, expect } from "@playwright/test";
test("component gallery renders the selector and supports theme changes", async ({
  page,
}) => {
  const url =
    "http://127.0.0.1:6006/iframe.html?viewMode=story&id=orchard--recipe-selector&globals=appearance:dark";
  await page.goto(url);
  await expect(
    page.locator("#storybook-root .recipes article:visible"),
  ).toHaveCount(1);
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  const title = page.locator("#storybook-root .recipes article:visible h2");
  const before = await title.textContent();
  await page.getByText("Another guide").click();
  await expect(title).not.toHaveText(before!);
});
