import { expect, it } from "vitest";
import type { TaskApproval } from "../api";
import { changedUnder, extraBudget } from "./taskDecision";

const task = (revision: string, state: "WAITING" | "READY" | "RUNNING" | "OUTCOME_UNKNOWN" | "EXPIRED"): TaskApproval => ({ id: "task", actor: "bot:fern", revision, state: `TASK_APPROVAL_STATE_${state}` });

it("sends only an allowance that adds something and can be counted", () => {
  expect(extraBudget("2", "0", "0")).toEqual({ tool_calls: 2, spend_usd: 0, egress_bytes: 0 });
  expect(extraBudget("0", "0.5", "0")).toEqual({ tool_calls: 0, spend_usd: 0.5, egress_bytes: 0 });
  expect(extraBudget("0", "0", "1.000001", 1_000_000)).toEqual({ tool_calls: 0, spend_usd: 0, egress_bytes: 1_000_001 });
  for (const [calls, spend, data] of [["0", "0", "0"], ["", "", ""], ["-1", "1", "0"], ["1.5", "0", "0"], ["1", "x", "0"], ["0", "0", "0.0000001"], ["0", "0", "1e20"]]) {
    expect(extraBudget(calls, spend, data, 1_000_000), `${calls} ${spend} ${data}`).toBeUndefined();
  }
  expect(extraBudget("0", "0", "1.5")).toBeUndefined();
});

it("reports a change only where someone else moved a decision under the reader", () => {
  expect(changedUnder(task("1", "WAITING"), task("2", "WAITING"))).toBe(true);
  expect(changedUnder(task("1", "WAITING"), task("2", "READY"))).toBe(true);
  expect(changedUnder(task("2", "READY"), task("3", "WAITING"))).toBe(true);
  expect(changedUnder(task("1", "WAITING"), task("1", "WAITING"))).toBe(false);
  expect(changedUnder(task("1", "WAITING"), task("2", "READY"), "2")).toBe(false);
  expect(changedUnder(task("1", "READY"), task("2", "RUNNING"))).toBe(false);
  // It ran out of time, which keeps the revision.
  expect(changedUnder(task("1", "WAITING"), task("1", "EXPIRED"))).toBe(true);
});
