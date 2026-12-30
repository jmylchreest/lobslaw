import { describe, expect, it } from "vitest";
import go from "../../../internal/hearth/work.go?raw";
import { alreadyStarted, arrival, emptyDraft, JOB_TITLE_MAX_BYTES, jobCommand, jobRequest, jobTitle, openingDraft, type Attempts } from "./newJobDraft";
import type { Job } from "./model";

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

  it("is the same for words that are sent the same", () => {
    const attempts: Attempts = new Map();
    const first = jobRequest(attempts, { text: "Scan", bot: "" }).request;
    expect(jobRequest(attempts, { text: " Scan \n", bot: "" }).request).toBe(first);
  });

  it("is new when the person asks for something else", () => {
    const attempts: Attempts = new Map();
    const asked = { text: "Scan", bot: "fern", team: "hollow" };
    const first = jobRequest(attempts, asked).request;
    for (const other of [{ text: "Scan twice" }, { bot: "pip" }, { team: "other" }]) expect(jobRequest(attempts, { ...asked, ...other }).request).not.toBe(first);
  });
});

describe("what arrives", () => {
  const from = { jobs: [{ id: "j1", state: "delivered", team: "hollow", outcome: "Count [sample approval]", title: "Count", bot: "fern", formats: ["csv"] }] as Job[], team: "hollow", demo: true };
  const at = (query: string, handover?: { text?: string; bot?: string }) => arrival(new URLSearchParams(query), handover, from);

  it("is nothing for a plain address", () => {
    expect(at("")).toBeUndefined();
    expect(at("utm=1")).toBeUndefined();
    expect(at("", {})).toBeDefined();
  });

  it.each(["cadence=hourly", "example=Gone", "schedule", "from=gone", "from=gone&cadence=never"])("is a daily schedule for %s", query => {
    expect(at(query)?.when).toBe("daily");
  });

  it("offers the quick cadence only in the sample", () => {
    expect(at("cadence=quick")?.when).toBe("quick");
    expect(arrival(new URLSearchParams("cadence=quick"), undefined, { ...from, demo: false })?.when).toBe("daily");
  });

  it("brings a finished job with its hob, whether or not hobs have loaded", () => {
    expect(at("from=j1")).toMatchObject({ from: "j1", bot: "fern", text: "Count", title: "Count", formats: ["csv"], when: "daily" });
  });

  it("takes a button's words and hob", () => {
    expect(at("", { text: "Scan", bot: "" })).toMatchObject({ text: "Scan", bot: "", when: undefined });
  });
});

it("says which job a changed retry had started", () => {
  expect(alreadyStarted(new Error("the record changed; reload and try again: this request already started HOB-12"))).toBe(12);
  expect(alreadyStarted(new Error("the record changed; reload and try again"))).toBeUndefined();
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

  it("forgets an unwritten draft only when something arrives", () => {
    expect(openingDraft({ ...kept, text: "  " }, {})).toEqual(emptyDraft);
    const unwritten = { ...emptyDraft, when: "daily" as const, time: "07:15" };
    expect(openingDraft(unwritten)).toEqual(unwritten);
  });
});
