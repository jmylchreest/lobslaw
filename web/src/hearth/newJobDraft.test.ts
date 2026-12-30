import { describe, expect, it } from "vitest";
import go from "../../../internal/hearth/work.go?raw";
import { carriedJob, emptyDraft, JOB_TITLE_MAX_BYTES, jobCommand, jobRequest, jobTitle, openingDraft, type Attempts } from "./newJobDraft";

const bytes = (text: string) => new TextEncoder().encode(text).length;

describe("a job's title", () => {
  it("is the first line with words", () => {
    expect(jobTitle("\n  \n  Scan the prices \nThen write it up")).toBe("Scan the prices");
  });

  it("stays within the server's byte limit without splitting a character", () => {
    expect(go).toContain(`len(in.Title) > ${JOB_TITLE_MAX_BYTES}`);
    expect(bytes(jobTitle("a".repeat(300)))).toBe(JOB_TITLE_MAX_BYTES);
    const cut = jobTitle("a".repeat(JOB_TITLE_MAX_BYTES - 1) + "😀");
    expect(cut).toBe("a".repeat(JOB_TITLE_MAX_BYTES - 1));
  });
});

it("reads /job only as a whole first word", () => {
  expect(jobCommand("/job")).toBe("");
  expect(jobCommand("/job  scan the prices\nthen stop")).toBe("scan the prices\nthen stop");
  for (const text of ["/jobs list", "/jobscan", "please /job scan", "job scan", "/Job scan"]) expect(jobCommand(text), text).toBeUndefined();
});

describe("a job's request ID", () => {
  it("stays the same until the job is known to have started, whatever went wrong in between", () => {
    const attempts: Attempts = new Map();
    const asked = { text: "Scan", bot: "", team: "hollow" };
    const first = jobRequest(attempts, asked).request;
    jobRequest(attempts, { ...asked, text: "Scan twice" });
    expect(jobRequest(attempts, asked).request).toBe(first);
    jobRequest(attempts, asked).started();
    expect(jobRequest(attempts, asked).request).not.toBe(first);
  });

  it("is new when the person asks for something else", () => {
    const attempts: Attempts = new Map();
    const asked = { text: "Scan", bot: "fern", team: "hollow" };
    const first = jobRequest(attempts, asked).request;
    for (const other of [{ text: "Scan twice" }, { bot: "pip" }, { team: "other" }]) expect(jobRequest(attempts, { ...asked, ...other }).request).not.toBe(first);
  });
});

it("takes a carried draft only from its own router state", () => {
  expect(carriedJob({ job: { text: "Scan", bot: "fern" } })).toEqual({ text: "Scan", bot: "fern" });
  // An empty hob means Anyone, and empty text leaves the draft's words.
  expect(carriedJob({ job: { text: "", bot: "" } })).toEqual({ bot: "" });
  for (const state of [null, undefined, "x", { firstTask: "Scan" }, { job: { text: 3, bot: {} } }]) expect(carriedJob(state)).toEqual({});
});

describe("what the form opens with", () => {
  const kept = { text: "Scan", bot: "fern", title: "Prices", context: "a.txt", filename: "a.txt", when: "weekly" as const };

  it("is the kept draft, with the hob a button chose", () => {
    expect(openingDraft(kept, {})).toEqual(kept);
    expect(openingDraft(kept, { bot: "pip" })).toEqual({ ...kept, bot: "pip" });
    expect(openingDraft(kept, { bot: undefined, text: undefined })).toEqual(kept);
  });

  it("drops the old title and files when new words arrive", () => {
    expect(openingDraft(kept, { text: "Count" })).toEqual({ text: "Count", bot: "fern", title: undefined, context: undefined, filename: undefined, when: "weekly" });
  });

  it("forgets everything when nothing was written", () => {
    expect(openingDraft({ ...kept, text: "  " }, {})).toEqual(emptyDraft);
  });
});
