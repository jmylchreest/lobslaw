import { describe, expect, it } from "vitest";
import { ApiError } from "../api";
import go from "../../../internal/hearth/work.go?raw";
import { carriedJob, JOB_TITLE_MAX_BYTES, jobAttempt, jobCommand, jobTitle, type Attempts } from "./newJobDraft";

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

describe("a job sent again", () => {
  const job = { title: "Scan", outcome: "Scan", bot: "fern", team: "hollow", context: "", formats: ["pdf"] };
  const lost = new TypeError("Failed to fetch");

  it("goes exactly as first sent while its outcome is unknown, even after another job is refused", () => {
    const attempts: Attempts = new Map();
    const first = jobAttempt(attempts, { text: "Scan", bot: "" }, job);
    first.settle(lost);
    jobAttempt(attempts, { text: "Scan twice", bot: "" }, job).settle(new ApiError(400, "refused"));
    // Auto now resolves to another lead, but the person asked for the same thing.
    expect(jobAttempt(attempts, { text: "Scan", bot: "" }, { ...job, bot: "pip", context: "New notes" }).sent).toBe(first.sent);
  });

  it("is new once the server has answered, or when the person asks for something else", () => {
    const attempts: Attempts = new Map();
    const asked = { text: "Scan", bot: "fern", team: "hollow" };
    const sent = (error?: unknown) => { const attempt = jobAttempt(attempts, asked, job); attempt.settle(error); return attempt.sent.request; };
    const lostOnce = sent(lost);
    expect(sent(new ApiError(502, "Bad gateway"))).toBe(lostOnce);
    expect(sent(new ApiError(409, "request already accepted"))).toBe(lostOnce);
    expect(sent()).toBe(lostOnce);
    expect(sent(new ApiError(400, "refused"))).not.toBe(lostOnce);
    for (const other of [{ text: "Scan twice" }, { bot: "pip" }, { team: "other" }]) expect(jobAttempt(attempts, { ...asked, ...other }, job).sent.request).not.toBe(lostOnce);
  });
});

it("takes a carried draft only from its own router state", () => {
  expect(carriedJob({ job: { text: "Scan", bot: "fern" } })).toEqual({ text: "Scan", bot: "fern" });
  for (const state of [null, undefined, "x", { firstTask: "Scan" }, { job: { text: 3, bot: {} } }]) expect(carriedJob(state)).toEqual({ text: "", bot: "" });
});
