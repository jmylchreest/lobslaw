import { describe, expect, it, vi } from "vitest";
import type { Bot, Group } from "../../api";
import { newJobForm } from "./newJobForm";

const bots = [
  { id: "bracken", enabled: true, is_coordinator: true, group_id: "team" },
  { id: "fern", enabled: true, group_id: "team" },
  { id: "moss", enabled: false, group_id: "team" },
] as Bot[];
const from = { bots, team: { id: "team" } as Group, notes: { fern: "Use totals." }, timezone: "Europe/London" };
const draft = { text: "Review the queue", bot: "fern" };
const job = { title: "Review the queue", outcome: "Review the queue", bot: "fern", team: "team", context: "Use totals.", formats: ["pdf"] };

describe("new job", () => {
  it("starts now unless told otherwise, with a PDF", () => {
    expect(newJobForm(draft, from)).toMatchObject({ when: "now", formats: ["pdf"], job, problem: "", missing: "" });
    expect(newJobForm(draft, { ...from, asked: "daily" }).when).toBe("daily");
    expect(newJobForm({ ...draft, when: "weekly" }, { ...from, asked: "daily" }).when).toBe("weekly");
  });

  it.each([
    [{ when: "daily" as const }, { cadence: "daily", time: "06:30", timezone: "Europe/London" }],
    [{ when: "weekdays" as const, time: "08:00" }, { cadence: "weekdays", time: "08:00", timezone: "Europe/London" }],
    [{ when: "weekly" as const, days: [2] }, { cadence: "weekly", time: "06:30", timezone: "Europe/London" }],
    [{ when: "once" as const, time: "09:00", date: "2026-12-24", days: [1], zone: "Asia/Tokyo" }, { cadence: "once", time: "09:00", date: "2026-12-24", timezone: "Asia/Tokyo" }],
    [{ when: "custom" as const, time: "07:15", date: "2026-12-24", days: [5, 1] }, { cadence: "custom", time: "07:15", days: [1, 5], timezone: "Europe/London" }],
  ])("saves %o as its own request body", (timing, body) => {
    expect(newJobForm({ ...draft, ...timing }, from).schedule).toEqual({ ...job, ...body });
  });

  it("says what still stops it", () => {
    expect(newJobForm({ ...draft, when: "custom" }, from).problem).toBe("Choose at least one day.");
    expect(newJobForm({ ...draft, when: "once", date: "" }, from).problem).toBe("Choose a date.");
    expect(newJobForm({ text: "  ", bot: "" }, from).missing).toBe("Describe the job first.");
    expect(newJobForm({ text: "x", bot: "" }, { ...from, bots: [] }).missing).toBe("No hob is on duty.");
  });

  it("gives an off-duty hob's job to the lead", () => {
    expect(newJobForm({ ...draft, bot: "moss" }, from)).toMatchObject({ bot: "", taker: "bracken" });
  });

  it("titles a job from its first line, or as typed", () => {
    expect(newJobForm({ text: "\n Scan \nThen more", bot: "" }, from).job).toMatchObject({ title: "Scan", outcome: "Scan \nThen more" });
    expect(newJobForm({ ...draft, title: " Prices ", context: "a.txt" }, from).job).toMatchObject({ title: "Prices", context: "a.txt" });
  });

  it.each(["价".repeat(100), "a".repeat(100)])("gives %s the same title now and on a schedule", text => {
    const form = newJobForm({ text, bot: "", when: "daily" }, from);
    expect(form.schedule.title).toBe(form.job.title);
    expect(new TextEncoder().encode(form.job.title).length).toBeLessThanOrEqual(180);
    const typed = newJobForm({ text: "x", title: text.repeat(2), bot: "" }, from);
    expect(new TextEncoder().encode(typed.job.title).length).toBeLessThanOrEqual(180);
  });

  it("sends typed context and files together, within the server's limit", () => {
    const files = [{ name: "a.txt", text: "AAA" }, { name: "b.txt", text: "BBB" }];
    expect(newJobForm({ ...draft, context: "links", files }, from).job.context).toBe("links\n\na.txt\nAAA\n\nb.txt\nBBB");
    expect(newJobForm({ ...draft, files }, from).job.context).toBe("Use totals.\n\na.txt\nAAA\n\nb.txt\nBBB");
    expect(newJobForm({ ...draft, context: "价".repeat(9334) }, from).missing).toContain("too long");
  });

  it.each(["", "Local"])("starts from the browser's zone when the saved zone is %o", saved => {
    const zone = vi.spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions").mockReturnValue({ timeZone: "America/Chicago" } as Intl.ResolvedDateTimeFormatOptions);
    try {
      expect(newJobForm(draft, { ...from, timezone: saved }).zone).toBe("America/Chicago");
    } finally {
      zone.mockRestore();
    }
  });
});
