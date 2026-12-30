import { expect, it } from "vitest";
import { homeWords, type HomeFacts } from "./homeWords";

const words = (facts: Partial<HomeFacts> = {}) => homeWords({ needs: 0, running: 0, due: 0, hour: 10, ...facts });

it("counts what needs the reader, and only calls a short evening list nearly done", () => {
  expect(words({ needs: 2, running: 2, hour: 19 })).toEqual({ title: "Nearly done for today.", intro: "Two requests, two jobs still running." });
  expect(words({ needs: 1, hour: 9 })).toEqual({ title: "One thing needs you.", intro: "One request, nothing else running." });
  expect(words({ needs: 3, running: 1, hour: 19 })).toEqual({ title: "Three things need you.", intro: "Three requests, one job still running." });
  expect(words({ needs: 12 }).title).toBe("12 things need you.");
});

it("says the day is done only in the evening with nothing left to run", () => {
  expect(words({ hour: 19 })).toEqual({ title: "All done for today.", intro: "Nobody needs you. Nothing is running." });
  expect(words({ hour: 10 }).title).toBe("All clear.");
  expect(words({ hour: 2 }).title).toBe("All done for today.");
  expect(words({ hour: 19, due: 1 }).title).toBe("All quiet for now.");
  expect(words({ hour: 19, running: 2 })).toEqual({ title: "Nothing needs you tonight.", intro: "Nobody needs you. Two jobs still running." });
  expect(words({ hour: 10, running: 1 }).title).toBe("Work is under way.");
});

it("claims nothing before the first check, or when records are missing", () => {
  expect(words({ checking: true }).title).toBe("Checking the house.");
  expect(words({ partial: true, running: 1 })).toEqual({ title: "Not everything loaded.", intro: "Nothing needs you in what did load. One job still running." });
  // What did load and needs you is still said.
  expect(words({ checking: true, needs: 1 }).title).toBe("One thing needs you.");
});
