import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { describe, expect, it } from "vitest";
import type { InboxItem } from "../../api";
import { LiveJobCard } from "./LiveJobCard";
import type { LiveJob, LiveJobStatus } from "../../lib/liveJobs";
import type { Progress } from "../../lib/model";
import { PROGRESS_STALE_MS, progressAge, progressForHob, progressForWork, progressView, segmentFills, serverNow } from "../../lib/progress";

const now = Date.parse("2026-12-09T12:00:00Z");
const at = (ago: number) => new Date(now - ago).toISOString();
const entry = (fields: Partial<Progress> = {}): Progress => ({ bot: "pip", team: "ours", step: "Comparing three pricing pages", percent: 60, updated: at(12_000), ...fields });

describe("hob progress", () => {
  it("reads a fresh report with its percent and age", () => {
    const view = progressView(entry(), now);
    expect(view).toEqual({ bot: "pip", step: "Comparing three pricing pages", percent: 60, age: 12_000, stale: false });
    expect(progressAge(view)).toBe("updated 12s ago");
    expect(progressAge(progressView(entry({ updated: at(3 * 60_000) }), now))).toBe("updated 3m ago");
  });

  it("keeps a report with no percent as words only", () => {
    expect(progressView(entry({ percent: undefined }), now).percent).toBeUndefined();
  });

  it("drops a stale report's percent and says how long the hob has been quiet", () => {
    const view = progressView(entry({ updated: at(PROGRESS_STALE_MS + 60_000) }), now);
    expect(view).toMatchObject({ stale: true, percent: undefined });
    expect(progressAge(view)).toBe("no update for 6m");
    expect(progressView(entry({ updated: at(PROGRESS_STALE_MS) }), now).stale).toBe(false);
  });

  it("matches work by job, turn or task, newest first, and a hob by its newest report", () => {
    const entries = [entry({ turn: "turn-1", step: "newest" }), entry({ task: "task-1", job: "job-1", step: "task" }), entry({ bot: "fern", task: "task-2", step: "fern" })];
    expect(progressForWork(entries, { job: "job-1" })?.step).toBe("task");
    expect(progressForWork(entries, { turn: "turn-1" })?.step).toBe("newest");
    expect(progressForWork(entries, { tasks: ["task-2"] })?.step).toBe("fern");
    expect(progressForWork(entries, { turn: "other", tasks: [] })).toBeUndefined();
    expect(progressForWork(undefined, { job: "job-1" })).toBeUndefined();
    expect(progressForHob(entries, "fern")?.step).toBe("fern");
    expect(progressForHob(entries, "bracken")).toBeUndefined();
  });

  it("ages reports by the server's clock", () => {
    expect(serverNow({ now: "2026-12-09T12:00:00Z" })).toBe(now);
  });
});

describe("the job card's progress", () => {
  const step = (id: string, status: LiveJobStatus, fields: Partial<InboxItem> = {}) => ({
    status, item: { id, recipient: id === "check" ? "fern" : "pip", sender: "bot:bracken", kind: "task", subject: id, status: status === "done" ? "done" : "claimed", origin_turn_id: "turn-1", created_at: at(60_000), ...fields } as InboxItem,
  });
  const card = (steps: LiveJob["steps"], progress?: Progress[]) => renderToStaticMarkup(<MemoryRouter>
    <LiveJobCard job={{ id: "turn-1", at: 0, steps }} title="Workshop brief" reports={[]} names={new Map([["bracken", "Bracken"]])} progress={progress} now={now} onChanged={() => {}} />
  </MemoryRouter>);
  const running = [step("check", "done"), step("write", "working")];

  it("fills the segments as a share of the whole job and names the lead's step beside the step count", () => {
    const html = card(running, [entry({ turn: "turn-1", bot: "bracken", step: "Pip is summarising \u202Ethe notes", percent: 70 })]);
    expect(html).toContain('<i data-status="done" data-fill="" style="--hb-fill:100%"></i><i data-status="working" data-fill="" style="--hb-fill:40%"></i>');
    expect(html).toMatch(/<span class="hb-live-job-line">Step 2 of 2 · 70%/);
    expect(html).toContain('<span class="hb-progress-note"><strong>Bracken</strong> <bdi>Pip is summarising \u202Ethe notes</bdi> <span class="hb-progress-age">· updated 12s ago</span></span>');
    // Job details repeats the step whole, since the summary line ellipsises it.
    expect(html).toMatch(/<p class="hb-live-job-report"><span class="hb-progress-note">/);
  });

  it("fills 30% of a two-step job inside the first segment and leaves the second in its own state", () => {
    const html = card([step("check", "working"), step("write", "queued")], [entry({ turn: "turn-1", bot: "bracken", percent: 30 })]);
    expect(html).toContain('<i data-status="working" data-fill="" style="--hb-fill:60%"></i><i data-status="queued"></i>');
  });

  it("fills 50% of a three-step job to the middle of the second segment", () => {
    const html = card([step("check", "done"), step("write", "working"), step("send", "queued")], [entry({ turn: "turn-1", bot: "bracken", percent: 50 })]);
    expect(html).toContain('<i data-status="done" data-fill="" style="--hb-fill:100%"></i><i data-status="working" data-fill="" style="--hb-fill:50%"></i><i data-status="queued"></i>');
  });

  it("shows step status and count only when no hob has reported, or the report has no percent", () => {
    const silent = card(running, [entry({ turn: "other" })]);
    expect(silent).not.toContain("hb-progress-note");
    for (const html of [silent, card(running, [entry({ turn: "turn-1", bot: "bracken", percent: undefined })])]) {
      expect(html).toContain('<i data-status="done"></i><i data-status="working"></i>');
      expect(html).not.toContain("data-fill");
      expect(html).toMatch(/<span class="hb-live-job-line">Step 2 of 2 · \d/);
    }
  });

  it("shows a stale report without its percent, and nothing once the job is over", () => {
    const stale = card(running, [entry({ turn: "turn-1", bot: "bracken", updated: at(PROGRESS_STALE_MS + 60_000) })]);
    expect(stale).not.toContain("data-fill");
    expect(stale).toContain('<span class="hb-progress-note stale">');
    expect(stale).toContain("no update for 6m");
    expect(card([step("check", "done"), step("write", "done")], [entry({ turn: "turn-1" })])).not.toContain("hb-progress-note");
  });

  it("matches a hob's report on its own task", () => {
    const html = card([step("check", "working", { task_id: "task-1" }), step("write", "queued")], [entry({ task: "task-1", bot: "fern", percent: 40 })]);
    expect(html).toContain('<i data-status="working" data-fill="" style="--hb-fill:80%"></i><i data-status="queued"></i>');
  });
});

describe("segment fills", () => {
  it("spreads a job-level percent over equal steps", () => {
    expect(segmentFills(2, 30)).toEqual([0.6, 0]);
    expect(segmentFills(2, 70)[0]).toBe(1);
    expect(segmentFills(2, 70)[1]).toBeCloseTo(0.4);
    expect(segmentFills(3, 50)).toEqual([1, 0.5, 0]);
    expect(segmentFills(3, 100)).toEqual([1, 1, 1]);
    expect(segmentFills(2, undefined)).toEqual([0, 0]);
  });
});
