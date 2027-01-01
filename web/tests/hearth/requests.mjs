// Requests for your approval, in chat and on Home.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post }) => {
  // Answered first, so only the requests asked for below are waiting.
  await post("/v1/hearth/jobs/pricing-scan", { action: "approve" });
  // A real task is reviewed on its own page.
  const approvalsContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const approvalsPage = await approvalsContext.newPage();
  await approvalsPage.goto(origin);
  const asked = await approvalsPage.evaluate(() => fetch("/v1/hearth/jobs", { method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ request: "second-sample", title: "Second pricing scan", outcome: "Check the last source [sample approval]", bot: "hazel", team: "hollow", context: "", formats: [] }) }).then(r => r.ok));
  assert.ok(asked, "could not ask Hazel for another sample request");
  await approvalsPage.goto(origin + "/bots/hazel");
  const hazelRequest = approvalsPage.getByRole("main").getByRole("region", { name: "Hazel wants to open Sample notebook", exact: true });
  await hazelRequest.getByText("Read-only, for Second pricing scan only. The job is paused.", { exact: true }).waitFor();
  const hazelApprove = hazelRequest.getByRole("button", { name: "Approve once", exact: true });
  await expect(hazelApprove).toHaveAccessibleDescription("Hazel wants to open Sample notebook");
  await hazelApprove.click();
  await hazelRequest.waitFor({ state: "detached" });

  // Quill's task is mocked. Real tasks only offer Review and Ask why.
  const quillTask = { id: "review-task", actor: "bot:quill", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: new Date().toISOString(),
    operation: { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page", grantable: true, labels: ["reads"] } };
  await approvalsContext.route("**/v1/task-approvals?**", route => route.fulfill({ json: { records: [quillTask] } }));
  await approvalsPage.goto(origin + "/bots/quill");
  const quillRequest = approvalsPage.getByRole("main").getByRole("region", { name: "Quill needs your approval", exact: true });
  await quillRequest.getByRole("link", { name: "Review", exact: true }).waitFor();
  assert.deepEqual(await quillRequest.getByRole("button").allInnerTexts(), ["Ask Quill why"]);
  await approvalsPage.goto(origin);
  const quillCard = approvalsPage.getByRole("main").getByRole("article", { name: "Quill needs your approval", exact: true });
  await expect(quillCard.getByRole("link", { name: "Review", exact: true })).toHaveAttribute("href", "/approvals/review-task");
  assert.equal(await quillCard.getByRole("button", { name: "Approve once", exact: true }).count(), 0);
  await approvalsContext.close();
});
