import { expect, it } from "vitest";
import { describeEmbeddedSchedules, receiptCadence } from "./scheduleReceiptTime";

it("keeps uncommon cron expressions for receipt and schedule callers", () => {
  expect(receiptCadence("CRON_TZ=Europe/London 0  9  1  *  *")).toEqual({ label: "0 9 1 * *", timezone: "Europe/London" });
  expect(receiptCadence("0 9 1 * *").label).toBe("0 9 1 * *");
  expect(receiptCadence().label).toBe("Custom schedule");
});

it("describes embedded schedules under a separate export", () => {
  expect(describeEmbeddedSchedules("Run CRON_TZ=UTC 0 9 * * 1; then */5 * * * *."))
    .toBe("Run Mondays at 09:00 (UTC); then Every 5 minutes.");
  expect(describeEmbeddedSchedules("Run CRON_TZ=UTC 0 9 1 * *."))
    .toBe("Run Custom schedule (UTC).");
  expect(describeEmbeddedSchedules("Keep this instruction.")).toBe("Keep this instruction.");
});
