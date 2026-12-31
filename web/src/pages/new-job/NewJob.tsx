import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { Link, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { ApiError } from "../../api";
import { JobSummary } from "../../features/job-summary";
import { StartKind } from "../../features/start-kind";
import { useDesk } from "../../frame/DeskProvider";
import { HobPortrait } from "../../hearth/HobPortrait";
import { jobTaker } from "../../hearth/jobTaker";
import { threadPath } from "../../hearth/jobThreads";
import { hearthApi, previewSchedule, type Job, type ScheduleRequest, type Snapshot } from "../../hearth/model";
import { arrival, asRepeat, attemptKey, emptyDraft, jobRequest, openingDraft, type FormDraft } from "../../hearth/newJobDraft";
import { botName } from "../../hearth/presentation";
import {
  cadenceOptions, deliveryFormats, nowSentence, ONCE_MAX_DAYS, runLabel, scheduleSentence, scheduleSuggestions,
  weekdays, zoneDate, zoneOptions,
} from "../../hearth/schedule";
import { saveOnce, startedAs } from "../../hearth/sent";
import { browserTimeZone, isTimeZone } from "../../hearth/timezone";
import { moveFocus } from "../../lib/focus";
import { inTime } from "../../lib/inTime";
import { useOpenPage } from "../../lib/openPage";
import { PanelPage } from "../../templates/panel-page";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Columns } from "../../ui/columns";
import { Disclosure } from "../../ui/disclosure";
import { Field } from "../../ui/field";
import { Notice } from "../../ui/notice";
import { PillChoice, PillToggles } from "../../ui/pills";
import { SelectPill } from "../../ui/select-pill";
import { Stack } from "../../ui/stack";
import { Toolbar } from "../../ui/toolbar";
import { newJobForm } from "./newJobForm";

// Long enough that typing the job does not ask the server for runs on every keystroke.
const PREVIEW_DELAY_MS = 500;

type RunsPreview = { key: string; runs?: string[]; error?: string };

export function NewJob() {
  const { state, bots, team, mutate, reload, setMessage, jobForm } = useDesk();
  const { memory, sending, setSending, round } = jobForm;
  const navigate = useNavigate();
  const location = useLocation();
  const [query] = useSearchParams();

  const [opening] = useState(() => {
    const brought = arrival(query, memory.handover, { jobs: state.jobs ?? [], team: team?.id, demo: state.demo });
    return { draft: asRepeat(openingDraft(memory.draft, brought), query.get("repeat"), state.demo), focus: !!memory.handover };
  });
  const visit = (location.state as { visit?: string } | null)?.visit ?? location.key;
  const [draft, setDraft] = useState(opening.draft);
  const [runs, setRuns] = useState<RunsPreview>();
  const [retry, setRetry] = useState(0);
  const [error, setError] = useState("");
  const [fileError, setFileError] = useState("");
  const [doing, setDoing] = useState<"submit" | "try">();
  // An earlier try was saved with other settings.
  const [changed, setChanged] = useState(false);
  const fileInput = useRef<HTMLInputElement>(null);
  const [shown, setShown] = useState(round);
  const field = useRef<HTMLTextAreaElement>(null);
  const starter = useRef<HTMLButtonElement>(null);
  const open = useOpenPage();
  const running = useRef(false);
  const statusId = useId();

  // A send that finished while away clears this page too.
  if (shown !== round) {
    setShown(round);
    setDraft(memory.draft);
    setError("");
    setFileError("");
    setChanged(false);
  }

  // The address says only whether this is a schedule, so a reload keeps that.
  function address(when: FormDraft["when"]) {
    const search = !when || when === "now" ? "" : `?repeat=${when}`;
    if (search !== location.search) navigate({ pathname: location.pathname, search }, { replace: true, state: { visit } });
  }

  useEffect(() => {
    memory.draft = opening.draft;
    delete memory.handover;
    // Starts that worked are forgotten, unless their words are still here.
    if (!sending) for (const [key, request] of memory.attempts) {
      if (key !== attempt && startedAs(state.jobs, request)) memory.attempts.delete(key);
    }
    // What arrived is read once, so Back and reload can't bring it again.
    address(opening.draft.when);
    if (opening.focus) moveFocus(document.activeElement, field.current);
  }, []);

  // Whatever had focus may have gone with the draft.
  const first = useRef(round);
  useEffect(() => {
    // A button that has just been disabled counts as gone.
    const stuck = document.activeElement?.matches(":disabled") ? document.activeElement : null;
    if (shown !== first.current) moveFocus(stuck, field.current);
  }, [shown]);

  const form = newJobForm(draft, { bots, team, notes: state.notes, timezone: state.prefs.timezone });
  const { when, zone, timing, bot, title, formats, taker, problem, missing } = form;
  const hobs = bots.filter(b => b.enabled);
  const who = taker ? botName(bots, taker) : "";
  const previewKey = when !== "now" && !missing && !problem ? JSON.stringify(form.schedule) : "";
  const current = runs && runs.key === previewKey ? runs : undefined;
  const busy = sending;
  const source = state.jobs?.find(job => job.id === draft.from && (!team || job.team === team.id));
  const attempt = attemptKey({ text: form.job.outcome, bot: form.job.bot, team: form.job.team });
  const startedJob = sending ? undefined : startedAs(state.jobs, memory.attempts.get(attempt));
  const files = draft.files ?? [];
  const holds = !!(draft.text || draft.title || draft.context || files.length || draft.from);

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
    if (running.current || sending || !open()) return;
    memory.draft = { ...memory.draft, ...patch };
    setDraft(memory.draft);
    setError("");
    setChanged(false);
    if (patch.when) address(patch.when);
  }

  function clear() {
    if (running.current || sending) return;
    if (startedJob) memory.attempts.delete(attempt);
    // It stays the kind of page it was.
    memory.draft = { ...emptyDraft, when: draft.when };
    setDraft(memory.draft);
    setError("");
    setFileError("");
    setChanged(false);
    moveFocus(document.activeElement, field.current);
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
      if (open()) setError((error as Error).message);
      else setMessage((error as Error).message);
    } finally {
      running.current = false;
      setSending(false);
    }
  }

  // The same request ID until the job is known to have started, so it never starts twice.
  async function start(keep: boolean, another = false) {
    const sent = draft.text;
    if (another) memory.attempts.delete(attempt);
    const { request, started } = jobRequest(memory.attempts, { text: form.job.outcome, bot: form.job.bot, team: form.job.team });
    let job: Job;
    try {
      job = await mutate<Job>("jobs", { ...form.job, request });
    } catch (error) {
      if (!(error instanceof ApiError)) throw new Error(`No reply, so it may have started. Pressing ${keep ? "Try it once" : "Start now"} again is safe.`);
      // A changed retry is refused; a reload shows what it had started.
      await reload();
      throw error;
    }
    started();
    if (open()) navigate(threadPath(job.id));
    else setMessage("Job started.");
    if (!keep) jobForm.clear(sent);
  }

  async function save() {
    const sent = draft.text;
    setChanged(false);
    const saved = await saveOnce(memory, {
      list: "schedules",
      read: async () => {
        const now = await hearthApi.get<Snapshot>("", inTime());
        await reload();
        return now;
      },
      send: request => mutate("schedules", { ...form.schedule, request }, inTime()),
      press: "Start the schedule",
    });
    if (saved === "changed") {
      if (open()) setChanged(true);
      else setMessage("Your earlier try was saved with other settings.");
      return;
    }
    setMessage("Schedule saved.");
    if (open()) navigate("/schedules");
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
      const added = { name: file.name, text: await file.text() };
      const kept = memory.draft.files ?? [];
      const next = [...kept.filter(other => other.name !== added.name), added];
      if (newJobForm({ ...memory.draft, files: next }, { bots, team, notes: state.notes, timezone: state.prefs.timezone }).tooLong) {
        setFileError(`${file.name} would make this too long to send. Shorten the context or remove a file.`);
      } else {
        change({ files: next });
        if (kept.some(other => other.name === added.name && other.text !== added.text)) setMessage(`${file.name} replaced the file of that name.`);
      }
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
    <PanelPage title="New job" actions={<StartKind current="job" />}>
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
            {holds && <Toolbar><Button onClick={clear}>Clear</Button></Toolbar>}
            {!draft.text && (
              <Toolbar label="Try">
                {scheduleSuggestions.map(s => <Button key={s.title} onClick={() => {
                  change({ title: s.title, text: s.outcome });
                  // The pressed suggestion leaves with the empty box.
                  moveFocus(document.activeElement, field.current);
                }}>{s.title}</Button>)}
              </Toolbar>
            )}
            <PillChoice label="Who does it?" hint={bot ? undefined : lead ? `With Anyone, ${botName(bots, lead)} picks.` : "No hob is on duty."}
              options={[{ value: "", label: "Anyone" }, ...hobs.map(b => ({ value: b.id, label: botName(bots, b.id), art: <HobPortrait bot={b.id} size={40} /> }))]}
              value={bot} onChange={bot => change({ bot })} />
            <PillChoice label="When?" value={when} onChange={when => change({ when })}
              options={[{ value: "now" as const, label: "Now" }, ...cadenceOptions.filter(o => !o.sampleOnly || state.demo)]} />
            {when !== "now" && (
              <Toolbar>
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
              </Toolbar>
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
            <Disclosure summary={files.length ? `Name, files and links (${files.map(f => f.name).join(", ")} attached)` : "Name, files and links"}>
              <Field label="Job title (optional)">
                {props => <input {...props} maxLength={180} value={draft.title ?? ""} onChange={e => change({ title: e.target.value })} />}
              </Field>
              <Field label="Add a text or CSV file" error={fileError}>
                {props => <input {...props} key={round} ref={fileInput} type="file" accept=".txt,.md,.csv,.json" onChange={e => {
                  void addFile(e.target.files?.[0]);
                  // So the same file can be chosen again.
                  e.target.value = "";
                }} />}
              </Field>
              {files.length > 0 && (
                <Toolbar label="Attached">
                  {files.map(file => <Button key={file.name} onClick={() => {
                    change({ files: files.filter(other => other !== file) });
                    moveFocus(document.activeElement, fileInput.current);
                  }}>Remove {file.name}</Button>)}
                </Toolbar>
              )}
              <Field label="Context or reference links">
                {props => <textarea {...props} maxLength={28000} rows={2} value={draft.context ?? ""} onChange={e => change({ context: e.target.value })} />}
              </Field>
            </Disclosure>
            {state.demo && (
              <Disclosure summary="Sample jobs">
                <Toolbar>
                  <Button onClick={() => change({ title: "Morning workshop brief", text: "Summarise the sample support queue and give me the next steps." })}>
                    Use sample brief
                  </Button>
                  <Button onClick={() => change({ title: "Check the orchard notebook", text: "Check the notebook for changed dates. [sample approval]", bot: "fern" })}>
                    Try an approval
                  </Button>
                </Toolbar>
              </Disclosure>
            )}
          </Stack>
          <JobSummary bot={taker} sentence={sentence} status={status} statusId={statusId}
            sending={busy ? when === "now" || doing === "try" ? "Starting the job…" : "Saving the schedule…" : undefined}
            runs={current?.runs?.map((at, i, all) => ({ at, label: runLabel(at, zone, timing.cadence, all[i - 1]) }))}
            note={`${who || "Your hob"} asks before opening a source for the first time or taking an action that needs approval.`}>
            {current?.error && <Toolbar><Button onClick={() => {
              // This button leaves while the answer is read out above.
              moveFocus(document.activeElement, document.getElementById(statusId));
              setRuns(undefined);
              setRetry(retry + 1);
            }}>Try the runs again</Button></Toolbar>}
            {error && !startedJob && <Notice>{error}</Notice>}
            {startedJob && (
              <Notice action={<ButtonLink to={threadPath(startedJob.id)} onClick={() => {
                memory.attempts.delete(attempt);
                // A schedule being set up outlives its trial run.
                if (when === "now") jobForm.clear(draft.text);
              }}>Open HOB-{startedJob.number}</ButtonLink>}>
                This has already started as HOB-{startedJob.number}.
              </Notice>
            )}
            {changed && (
              <Notice action={<ButtonLink to="/schedules">Open Schedules</ButtonLink>}>
                Your earlier try was saved with other settings. Start the schedule again to add these too.
              </Notice>
            )}
            <Toolbar>
              <Button submit ref={when === "now" ? starter : undefined} tone="primary" busy={busy} disabled={!!blocked} describedBy={blocked ? statusId : undefined}>
                {busy && doing === "submit" ? when === "now" ? "Starting…" : "Saving…" : when === "now" ? "Start now" : "Start the schedule"}
              </Button>
              {when !== "now" && (
                <Button ref={starter} busy={busy} disabled={!!missing} describedBy={missing ? statusId : undefined} onClick={() => void send("try", () => start(true))}>
                  {busy && doing === "try" ? "Starting…" : "Try it once"}
                </Button>
              )}
              {startedJob && !missing && (
                <Button onClick={() => {
                  // This button leaves while the job is sent.
                  moveFocus(document.activeElement, starter.current);
                  void send(when === "now" ? "submit" : "try", () => start(when !== "now", true));
                }}>
                  {when === "now" ? "Start another" : "Try it again"}
                </Button>
              )}
            </Toolbar>
          </JobSummary>
        </Columns>
      </form>
    </PanelPage>
  );
}
