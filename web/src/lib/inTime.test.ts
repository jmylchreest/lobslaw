import { expect, it } from "vitest";
import { ApiError } from "../api";
import { whyNot } from "./inTime";

it("puts a failed request in plain words, and keeps the server's own", () => {
  expect(whyNot(new DOMException("signal timed out", "TimeoutError"))).toBe("It gave no answer in time.");
  expect(whyNot(new TypeError("Failed to fetch"))).toBe("There is no connection to it.");
  expect(whyNot(new ApiError(503, "storage is unavailable"))).toBe("storage is unavailable");
});
