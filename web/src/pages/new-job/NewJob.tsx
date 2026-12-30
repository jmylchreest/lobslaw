import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { Link, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { JobSummary } from "../../features/job-summary";
import { StartKind } from "../../features/start-kind";
import { useDesk } from "../../frame/DeskProvider";
import { HobPortrait } from "../../hearth/HobPortrait";
import { jobTaker } from "../../hearth/jobTaker";
import { threadPath } from "../../hearth/jobThreads";
import { previewSchedule, type Job, type ScheduleRequest } from "../../hearth/model";
import { carriedJob, jobRequest, openingDraft, type FormDraft } from "../../hearth/newJobDraft";
import { botName } from "../../hearth/presentation";
import {
  cadenceOptions, deliveryFormats, nowSentence, ONCE_MAX_DAYS, runLabel, scheduleSentence, scheduleSuggestions,
  weekdays, zoneDate, zoneOptions,
} from "../../hearth/schedule";
import { browserTimeZone, isTimeZone } from "../../hearth/timezone";
import { moveFocus } from "../../lib/focus";
import { PanelPage } from "../../templates/panel-page";
import { Button } from "../../ui/button";
import { Columns } from "../../ui/columns";
import { Disclosure } from "../../ui/disclosure";
import { Field } from "../../ui/field";
import { Inline } from "../../ui/inline";
import { Notice } from "../../ui/notice";
import { PillChoice, PillToggles } from "../../ui/pills";
import { SelectPill } from "../../ui/select-pill";
import { Stack } from "../../ui/stack";
import { newJobForm } from "./newJobForm";

// Long enough that typing the job does not ask the server for runs on every keystroke.
const PREVIEW_DELAY_MS = 500;

type RunsPreview = { key: string; runs?: string[]; error?: string };

export function NewJob() {
  const { state, bots, team, mutate, setMessage, jobForm } = useDesk();
  const { memory, sending, setSending } = jobForm;
  const navigate = useNavigate();
  const location = useLocation();
  const [query] = useSearchParams();
  const source = state.jobs?.find(job => job.id === query.get("from") && job.state === "delivered" && (!team || job.team === team.id));
  // An example picked on the empty Schedules page fills the form.
  const example = scheduleSuggestions.find(suggestion => suggestion.title === query.get("example"));
  const asked = cadenceOptions.find(option => option.value === query.get("cadence") && (!option.sampleOnly || state.demo))?.value
    ?? example?.cadence ?? (source || query.has("schedule") ? "daily" : undefined);

  const [opening] = useState(() => {
    // Each history entry fills the form once, so Back keeps later edits.
    if (memory.read.has(location.key)) return { draft: memory.draft, focus: false };
    const carried = carriedJob(location.state);
    const brought: Partial<FormDraft> = {
      // Chat's words come by router state, as they may be too private for an address.
      text: source
        ? state.demo ? source.outcome.replaceAll("[sample approval]", "").trim() : source.outcome
        : carried.text || example?.outcome || query.get("outcome") || undefined,
      title: source?.title ?? example?.title,
      bot: source && bots.some(b => b.id === source.bot && b.enabled) ? source.bot : carried.bot ?? query.get("bot") ?? undefined,
      formats: source?.formats,
    };
    const draft = openingDraft(memory.draft, brought);
    return { draft: asked ? { ...draft, when: undefined } : draft, focus: !!(location.state as { job?: unknown } | null)?.job };
  });
  const [draft, setDraft] = useState(opening.draft);
  const [runs, setRuns] = useState<RunsPreview>();
  const [retry, setRetry] = useState(0);
  const [error, setError] = useState("");
  const [fileError, setFileError] = useState("");
  const [doing, setDoing] = useState<"submit" | "try">();
  const field = useRef<HTMLTextAreaElement>(null);
  const live = useRef(true);
  const running = useRef(false);
  const statusId = useId();

  useEffect(() => {
    live.current = true;
    memory.read.add(location.key);
    memory.draft = opening.draft;
    if (opening.focus) moveFocus(document.activeElement, field.current);
    return () => { live.current = false; };
  }, []);

  const form = newJobForm(draft, { bots, team, notes: state.notes, timezone: state.prefs.timezone, asked });
  const { when, zone, timing, bot, title, formats, taker, problem, missing } = form;
  const hobs = bots.filter(b => b.enabled);
  const who = taker ? botName(bots, taker) : "";
  const previewKey = when !== "now" && !missing && !problem ? JSON.stringify(form.schedule) : "";
  const current = runs && runs.key === previewKey ? runs : undefined;
  const busy = sending;

  useEffect(() => {
    if (!previewKey) return;
    let wanted = true;
    const timer = setTimeout(() => {
      previewSchedule(JSON.parse(previewKey) as ScheduleRequest).then(
        preview => wanted && setRuns({ key: previewKey, runs: preview.runs }),
        (error: Error) => wanted && setRuns({ key: previewKey, error: error.message }),
      );
    }, PREVIEW_DELAY_MS);
    return () => {
      wanted = false;
      clearTimeout(timer);
    };
  }, [previewKey, retry]);

  function change(patch: Partial<FormDraft>) {
    if (running.current || sending || !live.current) return;
    memory.draft = { ...memory.draft, ...patch };
    setDraft(memory.draft);
    setError("");
  }

  async function send(kind: "submit" | "try", action: () => Promise<void>) {
    if (running.current || sending) return;
    running.current = true;
    setDoing(kind);
    setSending(true);
    setError("");
    try {
      await action();
    } catch (error) {
      if (live.current) setError((error as Error).message);
      else setMessage((error as Error).message);
    } finally {
      running.current = false;
      setSending(false);
    }
  }

  // The same request ID until the job is known to have started, so it never starts twice.
  async function start(keep: boolean) {
    const sent = draft.text;
    const { request, started } = jobRequest(memory.attempts, { text: sent, bot: draft.bot, team: team?.id });
    const job = await mutate<Job>("jobs", { ...form.job, request });
    started();
    if (live.current) navigate(threadPath(job.id));
    else setMessage("Job started.");
    if (!keep) jobForm.clear(sent);
  }

  async function save() {
    const sent = draft.text;
    await mutate("schedules", form.schedule);
    setMessage("Schedule saved.");
    if (live.current) navigate("/schedules");
    jobForm.clear(sent);
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    if (missing || problem) return;
    void send("submit", () => when === "now" ? start(false) : save());
  }

  async function addFile(file?: File) {
    if (!file) return;
    setFileError("");
    if (file.size > 24000 || !/\.(txt|md|csv|json)$/i.test(file.name)) {
      setFileError("Choose a text, Markdown, JSON or CSV file under 24 KB.");
      return;
    }
    try {
      const contents = await file.text();
      change({ context: `${file.name}\n${contents}`, filename: file.name });
    } catch {
      setFileError("Could not read the file");
    }
  }

  const clock = when === "quick" ? "" : ` at ${timing.time}`;
  const status = problem || missing
    || (when === "now" ? ""
      : current?.error
        || (current?.runs ? `First run: ${runLabel(current.runs[0], zone, timing.cadence)}${clock}, ${zone} time.` : "Working out the next runs…"));
  const blocked = missing || problem;
  const saved = isTimeZone(state.prefs.timezone) ? state.prefs.timezone : "";
  const zoneOrigin = zone === saved ? "from Settings" : zone === browserTimeZone() ? "from this browser" : "chosen here";
  const sentence = when === "now" ? nowSentence({ who, title, formats }) : scheduleSentence({ who, title, form: timing, formats });
  const lead = jobTaker(bots, "", undefined, null).bot;

  return (
    <PanelPage title="New job" actions={<StartKind current="job" search={location.search} />}>
      {source && (
        <p>Drafted from <Link to={`/jobs/${encodeURIComponent(source.id)}`}>{source.title}</Link>. Edit the reusable steps and timing before saving.</p>
      )}
      <form onSubmit={submit} aria-busy={busy || undefined}>
        <Columns lead>
          <Stack>
            <Field label="What needs doing?">
              {props => <textarea {...props} ref={field} required maxLength={12000} rows={4} readOnly={busy}
                placeholder="Compare our prices with three competitors." value={draft.text} onChange={e => change({ text: e.target.value })} />}
            </Field>
            {!draft.text && (
              <Inline label="Try">
                {scheduleSuggestions.map(s => <Button key={s.title} onClick={() => change({ title: s.title, text: s.outcome })}>{s.title}</Button>)}
              </Inline>
            )}
            <PillChoice label="Who does it?" hint={bot ? undefined : lead ? `With Anyone, ${botName(bots, lead)} picks.` : "No hob is on duty."}
              options={[{ value: "", label: "Anyone" }, ...hobs.map(b => ({ value: b.id, label: botName(bots, b.id), art: <HobPortrait bot={b.id} size={40} /> }))]}
              value={bot} onChange={bot => change({ bot })} />
            <PillChoice label="When?" value={when} onChange={when => change({ when })}
              options={[{ value: "now" as const, label: "Now" }, ...cadenceOptions.filter(o => !o.sampleOnly || state.demo)]} />
            {when !== "now" && (
              <Inline>
                {when !== "quick" && (
                  <Field label="At">
                    {props => <input {...props} type="time" required value={timing.time} onChange={e => change({ time: e.target.value })} />}
                  </Field>
                )}
                {when === "once" && (
                  <Field label="Date">
                    {props => <input {...props} type="date" required min={zoneDate(zone)} max={zoneDate(zone, ONCE_MAX_DAYS)}
                      value={timing.date} onChange={e => change({ date: e.target.value })} />}
                  </Field>
                )}
                <SelectPill label="Time zone" icon="clock" value={zone} onChange={zone => change({ zone })}
                  options={zoneOptions(zone).map(z => ({ value: z, label: z }))} />
                <span>{zoneOrigin}</span>
              </Inline>
            )}
            {when === "custom" && (
              <PillToggles label="Days" selected={timing.days.map(String)}
                options={weekdays.map(w => ({ value: String(w.day), label: w.short, name: w.name }))}
                onToggle={value => {
                  const day = Number(value);
                  change({ days: timing.days.includes(day) ? timing.days.filter(d => d !== day) : [...timing.days, day] });
                }} />
            )}
            <PillToggles label="What do you want back?" fixed="A note, always" hint="Files are attached to the note and saved to your library."
              options={deliveryFormats} selected={formats as (typeof deliveryFormats)[number]["value"][]}
              onToggle={format => change({ formats: deliveryFormats.map(f => f.value).filter(f => (f === format) !== formats.includes(f)) })} />
            <Disclosure summary="Name, files and links">
              <Field label="Job title (optional)">
                {props => <input {...props} maxLength={180} value={draft.title ?? ""} onChange={e => change({ title: e.target.value })} />}
              </Field>
              <Field label="Add a text or CSV file" hint={draft.filename && `Added ${draft.filename}.`} error={fileError}>
                {props => <input {...props} type="file" accept=".txt,.md,.csv,.json" onChange={e => void addFile(e.target.files?.[0])} />}
              </Field>
              <Field label="Context or reference links">
                {props => <textarea {...props} maxLength={28000} rows={2} value={draft.context ?? ""} onChange={e => change({ context: e.target.value })} />}
              </Field>
            </Disclosure>
            {state.demo && (
              <Disclosure summary="Sample jobs">
                <Inline>
                  <Button onClick={() => change({ title: "Morning workshop brief", text: "Summarise the sample support queue and give me the next steps." })}>
                    Use sample brief
                  </Button>
                  <Button onClick={() => change({ title: "Check the orchard notebook", text: "Check the notebook for changed dates. [sample approval]", bot: "fern" })}>
                    Try an approval
                  </Button>
                </Inline>
              </Disclosure>
            )}
          </Stack>
          <JobSummary bot={taker} sentence={sentence} status={status} statusId={statusId}
            runs={current?.runs?.map((at, i, all) => ({ at, label: runLabel(at, zone, timing.cadence, all[i - 1]) }))}
            note={`${who || "Your hob"} asks before opening a source for the first time or taking an action that needs approval.`}>
            {current?.error && <Inline><Button onClick={() => { setRuns(undefined); setRetry(retry + 1); }}>Try the runs again</Button></Inline>}
            {error && <Notice>{error}</Notice>}
            <Inline>
              <Button submit tone="primary" busy={busy} disabled={!!blocked} describedBy={blocked ? statusId : undefined}>
                {busy && doing === "submit" ? when === "now" ? "Starting…" : "Saving…" : when === "now" ? "Start now" : "Start the schedule"}
              </Button>
              {when !== "now" && (
                <Button busy={busy} disabled={!!missing} describedBy={missing ? statusId : undefined} onClick={() => void send("try", () => start(true))}>
                  {busy && doing === "try" ? "Starting…" : "Try it once"}
                </Button>
              )}
            </Inline>
          </JobSummary>
        </Columns>
      </form>
    </PanelPage>
  );
}
