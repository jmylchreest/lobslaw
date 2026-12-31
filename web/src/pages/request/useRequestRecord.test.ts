import { expect, it } from "vitest";
import type { TaskApproval } from "../../api";
import { newer } from "./useRequestRecord";

it("never replaces a record with an older one", () => {
  const at = (revision: string) => ({ id: "task", actor: "bot:fern", revision }) as TaskApproval;
  expect(newer(at("10"), at("9")).revision).toBe("10");
  expect(newer(at("9"), at("10")).revision).toBe("10");
  expect(newer(undefined, at("1")).revision).toBe("1");
});
