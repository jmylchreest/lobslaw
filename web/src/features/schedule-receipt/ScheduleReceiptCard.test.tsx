import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import type { ScheduleReceipt } from "../../api";
import { ScheduleReceiptCard } from "./ScheduleReceiptCard";

it("shows the reminder's finished delivery outcome in its chat receipt", () => {
  for (const [status, label] of [["done", "Done"], ["failed", "Failed"], ["dispatched", "Dispatched"]]) {
    const receipt: ScheduleReceipt = { id: "stretch", kind: "once", turn_id: "turn", title: "Time to stretch", created_at: "2026-12-31T13:00:00Z", due_at: "2026-12-31T13:03:00Z", status };
    const html = renderToStaticMarkup(<ScheduleReceiptCard receipt={receipt} bot="fern" timezone="UTC" stale={false} reload={async () => {}} />);
    expect(html).toContain(`role="status">${label}`);
    if (status !== "dispatched") expect(html).not.toContain("Dispatched");
    expect(html).not.toContain("Cancel:");
  }
});
