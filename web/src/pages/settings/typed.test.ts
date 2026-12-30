import { expect, it } from "vitest";
import { finished, quietProblem } from "./typed";

const saved = { quietStart: "22:00", quietEnd: "07:00", timezone: "Europe/London" };
const times = ["quietStart", "quietEnd"] as const;

it("holds quiet times until the pair makes sense, so any range can be reached", () => {
  expect(finished(times, { quietStart: "07:00" }, saved)).toBeUndefined();
  expect(finished(times, { quietStart: "07:00", quietEnd: "22:00" }, saved)).toEqual({ quietStart: "07:00", quietEnd: "22:00" });
  expect(finished(times, { quietStart: "23:00" }, saved)).toEqual({ quietStart: "23:00" });
  expect(finished(times, { quietStart: "" }, saved)).toBeUndefined();
  expect(finished(times, { quietStart: "", quietEnd: "" }, saved)).toEqual({ quietStart: "", quietEnd: "" });
});

it("says what is missing", () => {
  expect(quietProblem({ quietStart: "", quietEnd: "07:00" })).toContain("Choose a start time too.");
  expect(quietProblem({ quietStart: "22:00", quietEnd: "" })).toContain("Choose an end time too.");
  expect(quietProblem({ quietStart: "22:00", quietEnd: "22:00" })).toContain("Start and end must be different.");
});

it("takes a typed zone only once there is one", () => {
  expect(finished(["timezone"], { timezone: " " }, saved)).toBeUndefined();
  expect(finished(["timezone"], { timezone: "UTC" }, saved)).toEqual({ timezone: "UTC" });
});
