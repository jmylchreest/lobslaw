import { expect, it } from "vitest";
import { receiptCadence } from "./scheduleReceiptTime";

it("keeps uncommon cron expressions for receipt and schedule callers", () => {
  expect(receiptCadence("CRON_TZ=Europe/London 0  9  1  *  *")).toEqual({ label: "0 9 1 * *", timezone: "Europe/London" });
  expect(receiptCadence("0 9 1 * *").label).toBe("0 9 1 * *");
  expect(receiptCadence().label).toBe("Custom schedule");
});

