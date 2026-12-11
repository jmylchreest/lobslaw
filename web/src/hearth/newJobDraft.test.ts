import { describe, expect, it } from "vitest";
import go from "../../../internal/hearth/work.go?raw";
import { carriedJob, JOB_TITLE_MAX_BYTES, jobCommand, jobTitle, jobToSend } from "./newJobDraft";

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

it("sends a job again as it was first sent, and a changed one as a new job", () => {
  const job = { title: "Scan", outcome: "Scan", bot: "fern", team: "hollow", context: "", formats: ["pdf"] };
  const sent = jobToSend(job);
  expect(jobToSend({ ...job, context: "New notes" }, sent)).toBe(sent);
  for (const change of [{ outcome: "Scan twice" }, { bot: "pip" }, { team: "other" }]) expect(jobToSend({ ...job, ...change }, sent).job.request).not.toBe(sent.job.request);
});

it("takes a carried draft only from its own router state", () => {
  expect(carriedJob({ job: { text: "Scan", bot: "fern" } })).toEqual({ text: "Scan", bot: "fern" });
  for (const state of [null, undefined, "x", { firstTask: "Scan" }, { job: { text: 3, bot: {} } }]) expect(carriedJob(state)).toEqual({ text: "", bot: "" });
});
