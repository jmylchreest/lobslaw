import type { Bot, Group } from "../../api";
import { jobTaker } from "../../hearth/jobTaker";
import type { Snapshot } from "../../hearth/model";
import { JOB_CONTEXT_MAX_BYTES, jobTitle, type FormDraft } from "../../hearth/newJobDraft";
import { scheduleRequest, scheduleZone, timingProblem, zoneDate, type ScheduleTimingForm } from "../../hearth/schedule";

type When = NonNullable<FormDraft["when"]>;

/** What the draft amounts to, and the bodies it sends. */
export function newJobForm(draft: FormDraft, { bots, team, notes, timezone, asked }: {
  bots: Bot[]; team?: Group; notes: Snapshot["notes"]; timezone: string; asked?: When;
}) {
  const when: When = draft.when ?? asked ?? "now";
  const zone = draft.zone ?? scheduleZone(timezone);
  const timing: ScheduleTimingForm = {
    cadence: when === "now" ? "daily" : when, time: draft.time ?? "06:30", date: draft.date ?? zoneDate(zone, 1), days: draft.days ?? [], zone,
  };
  // A hob remembered from before may have gone off duty since.
  const bot = bots.some(b => b.enabled && b.id === draft.bot) ? draft.bot : "";
  const taker = jobTaker(bots, bot, team, notes);
  const text = draft.text.trim();
  const title = draft.title?.trim() ?? "";
  const formats = draft.formats ?? ["pdf"];
  // Attached files follow what was typed.
  const files = draft.files ?? [];
  const context = [draft.context || taker.context, ...files.map(file => `${file.name}\n${file.text}`)].filter(Boolean).join("\n\n");
  const tooLong = new TextEncoder().encode(context).length > JOB_CONTEXT_MAX_BYTES;
  // Starting and scheduling send the same job, under one title rule.
  const job = { ...taker, context, formats, title: jobTitle(title || text), outcome: text };
  return {
    tooLong,
    when, zone, timing, bot, title, formats,
    taker: taker.bot,
    job,
    schedule: scheduleRequest(job, timing),
    problem: when === "now" ? "" : timingProblem(timing),
    missing: !text ? "Describe the job first." : !taker.bot ? "No hob is on duty." : tooLong ? "The context and files are too long to send. Shorten the text or remove a file." : "",
  };
}
