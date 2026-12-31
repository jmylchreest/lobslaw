import { expect, it } from "vitest";
import { homeWords, type HomeFacts } from "./homeWords";

const words = (facts: Partial<HomeFacts> = {}) => homeWords({ needs: 0, running: 0, due: 0, hour: 10, needsKnown: true, runningKnown: true, dayKnown: true, ...facts });

it("counts what needs the reader, and only calls a short evening list nearly done", () => {
  expect(words({ needs: 2, running: 2, hour: 19 })).toEqual({ title: "Nearly done for today.", intro: "Two requests, two jobs still running." });
  expect(words({ needs: 1, hour: 9 })).toEqual({ title: "One thing needs you.", intro: "One request, nothing else running." });
  expect(words({ needs: 3, running: 1, hour: 19 })).toEqual({ title: "Three things need you.", intro: "Three requests, one job still running." });
  expect(words({ needs: 12 }).title).toBe("12 things need you.");
});

it("calls a hob's question a question", () => {
  expect(words({ needs: 1, questions: 1 }).intro).toBe("One question, nothing else running.");
  expect(words({ needs: 3, questions: 1 }).intro).toBe("Two requests, one question, nothing else running.");
});

it("says the day is done only in the evening with the diary read and nothing ahead", () => {
  expect(words({ hour: 19 })).toEqual({ title: "All done for today.", intro: "Nobody needs you. Nothing is running." });
  for (const hour of [10, 19]) for (const due of [0, 1]) {
    expect(words({ hour, due, dayKnown: false })).toEqual({ title: "Nobody needs you.", intro: "Nothing is running. The calendar hasn’t been read." });
  }
  expect(words({ needs: 1, hour: 19, dayKnown: false }).title).toBe("One thing needs you.");
  expect(words({ running: 1, hour: 19, dayKnown: false }).title).toBe("Work is under way.");
  expect(words({ hour: 10 }).title).toBe("All clear.");
  expect(words({ hour: 2 }).title).toBe("All done for today.");
  expect(words({ hour: 19, due: 1 }).title).toBe("All quiet for now.");
  expect(words({ hour: 19, running: 2 })).toEqual({ title: "Nothing needs you tonight.", intro: "Nobody needs you. Two jobs still running." });
  expect(words({ hour: 10, running: 1 }).title).toBe("Work is under way.");
});

it("claims nothing it has not read", () => {
  expect(words({ checking: true, needsKnown: false }).title).toBe("Checking the house.");
  expect(words({ needsKnown: false, running: 1 })).toEqual({ title: "Not everything loaded.", intro: "Nothing needs you in what did load. One job still running." });
  expect(words({ needsKnown: false, hobsKnown: false }).intro).toBe("Couldn’t check what needs you.");
  expect(words({ runningKnown: false, hour: 19 })).toEqual({ title: "Nobody needs you.", intro: "Couldn’t check what is running." });
  // What did load and needs you is still said.
  expect(words({ needs: 1, needsKnown: false, runningKnown: false, hour: 19 })).toEqual({ title: "One thing needs you.", intro: "One request. There may be more." });
});
