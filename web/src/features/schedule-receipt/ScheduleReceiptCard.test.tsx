import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import type { ScheduleReceipt } from "../../api";
import { ScheduleReceiptCard } from "./ScheduleReceiptCard";

const receipt: ScheduleReceipt = { id: "once", kind: "once", turn_id: "chat", title: "Check the page", created_at: "2026-12-31T19:55:00Z", due_at: "2026-12-31T19:57:00Z", status: "done" };
const card = (change: Partial<ScheduleReceipt> = {}) => renderToStaticMarkup(<ScheduleReceiptCard receipt={{ ...receipt, ...change }} bot="fern" timezone="UTC" stale={false} reload={async () => {}} />);

it("shows the approval outcome without offering to retry the reminder", () => {
  const html = card({ status: "needs_approval" });
  expect(html).toContain("Didn&#x27;t run: needed your approval");
  expect(html).not.toContain("Dispatched");
  expect(html).not.toContain("<button");
});

it("keeps existing receipts and recurring controls unchanged", () => {
  expect(card()).toContain("Dispatched");
  expect(card({ status: "pending" })).toContain("Cancel: Check the page");
  const html = card({ kind: "recurring", status: "scheduled", outcome: "needs_approval" });
  expect(html).toContain("Didn&#x27;t run: needed your approval");
  expect(html).toContain("Pause: Check the page");
});
