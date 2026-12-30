import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { Link, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { JobSummary } from "../../features/job-summary";
import { StartKind } from "../../features/start-kind";
import { useDesk } from "../../frame/DeskProvider";
import { HobPortrait } from "../../hearth/HobPortrait";
import { jobTaker } from "../../hearth/jobTaker";
import { threadPath } from "../../hearth/jobThreads";
import { hearthApi, previewSchedule, type Job, type Routine, type ScheduleRequest, type Snapshot } from "../../hearth/model";
import { alreadyStarted, arrival, attemptKey, jobRequest, openingDraft, type FormDraft } from "../../hearth/newJobDraft";
import { botName } from "../../hearth/presentation";
import {
  cadenceOptions, deliveryFormats, nowSentence, ONCE_MAX_DAYS, runLabel, scheduleSentence, scheduleSuggestions,
  weekdays, zoneDate, zoneOptions,
} from "../../hearth/schedule";
import { saveOnce } from "../../hearth/saveOnce";
import { browserTimeZone, isTimeZone } from "../../hearth/timezone";
import { moveFocus } from "../../lib/focus";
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
    return { draft: openingDraft(memory.draft, brought), focus: !!memory.handover };
  });
  const [draft, setDraft] = useState(opening.draft);
  const [runs, setRuns] = useState<RunsPreview>();
  const [retry, setRetry] = useState(0);
  const [error, setError] = useState("");
  const [fileError, setFileError] = useState("");
  const [doing, setDoing] = useState<"submit" | "try">();
  // A job that had already started when it was sent again.
  const [begun, setBegun] = useState<{ number: number; text: string; forget: () => void }>();
  const [shown, setShown] = useState(round);
  const field = useRef<HTMLTextAreaElement>(null);
  const live = useRef(true);
  const running = useRef(false);
  const statusId = useId();

  // A send that finished while away clears this page too.
  if (shown !== round) {
    setShown(round);
    setDraft(memory.draft);
    setError("");
    setFileError("");
    setBegun(undefined);
  }

  useEffect(() => {
    live.current = true;
    memory.draft = opening.draft;
    delete memory.handover;
    // What arrived is read once, so Back and reload can't bring it again.
    if (location.search) navigate({ pathname: location.pathname }, { replace: true, state: { visit: location.key } });
    if (opening.focus) moveFocus(document.activeElement, field.current);
    return () => { live.current = false; };
  }, []);

  // Whatever had focus may have gone with the draft.
  const first = useRef(round);
  useEffect(() => {
    if (shown !== first.current) moveFocus(null, field.current);
  }, [shown]);

  const form = newJobForm(draft, { bots, team, notes: state.notes, timezone: state.prefs.timezone });
  const { when, zone, timing, bot, title, formats, taker, problem, missing } = form;
  const hobs = bots.filter(b => b.enabled);
  const who = taker ? botName(bots, taker) : "";
  const previewKey = when !== "now" && !missing && !problem ? JSON.stringify(form.schedule) : "";
  const current = runs && runs.key === previewKey ? runs : undefined;
  const busy = sending;
  const source = state.jobs?.find(job => job.id === draft.from);
  const startedJob = begun && state.jobs?.find(job => job.number === begun.number);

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
    setBegun(undefined);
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
    const { request, started } = jobRequest(memory.attempts, { text: form.job.outcome, bot: draft.bot, team: team?.id });
    let job: Job;
    try {
      job = await mutate<Job>("jobs", { ...form.job, request });
    } catch (error) {
      const number = alreadyStarted(error);
      if (!number) throw error;
      await reload();
      if (live.current) setBegun({ number, text: sent, forget: started });
      else setMessage(`This had already started as HOB-${number}.`);
      return;
    }
    started();
    if (live.current) navigate(threadPath(job.id));
    else setMessage("Job started.");
    if (!keep) jobForm.clear(sent);
  }

  async function save() {
    const sent = draft.text;
    const { outcome, bot, team: room } = form.schedule;
    const earlier = await saveOnce<Routine>({
      lost: memory.lost,
      key: attemptKey({ text: outcome, bot: draft.bot, team: team?.id }),
      held: state.schedules ?? [],
      read: async () => (await hearthApi.get<Snapshot>()).schedules ?? [],
      same: item => item.outcome === outcome && item.bot === bot && item.team === room,
      send: () => mutate("schedules", form.schedule),
      where: "Schedules",
    });
    if (earlier) await reload();
    setMessage(earlier ? "Your first try had already saved this schedule. Check its time here." : "Schedule saved.");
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
            <Disclosure summary={draft.filename ? `Name, files and links (${draft.filename} attached)` : "Name, files and links"}>
              <Field label="Job title (optional)">
                {props => <input {...props} maxLength={180} value={draft.title ?? ""} onChange={e => change({ title: e.target.value })} />}
              </Field>
              <Field label="Add a text or CSV file" hint={draft.filename && `Added ${draft.filename}.`} error={fileError}>
                {props => <input {...props} key={round} type="file" accept=".txt,.md,.csv,.json" onChange={e => {
                  void addFile(e.target.files?.[0]);
                  // So the same file can be chosen again.
                  e.target.value = "";
                }} />}
              </Field>
              <Field label="Context or reference links">
                {props => <textarea {...props} maxLength={28000} rows={2} value={draft.context ?? ""}
                  onChange={e => change({ context: e.target.value, ...(!e.target.value.trim() && { filename: undefined }) })} />}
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
            runs={current?.runs?.map((at, i, all) => ({ at, label: runLabel(at, zone, timing.cadence, all[i - 1]) }))}
            note={`${who || "Your hob"} asks before opening a source for the first time or taking an action that needs approval.`}>
            {current?.error && <Toolbar><Button onClick={() => {
              // This button leaves while the answer is read out above.
              moveFocus(document.activeElement, document.getElementById(statusId));
              setRuns(undefined);
              setRetry(retry + 1);
            }}>Try the runs again</Button></Toolbar>}
            {error && <Notice>{error}</Notice>}
            {begun && (
              <Notice action={startedJob && <ButtonLink to={threadPath(startedJob.id)} onClick={() => { begun.forget(); jobForm.clear(begun.text); }}>Open HOB-{begun.number}</ButtonLink>}>
                This has already started as HOB-{begun.number}. Starting it again would run it twice.
              </Notice>
            )}
            <Toolbar>
              <Button submit tone="primary" busy={busy} disabled={!!blocked} describedBy={blocked ? statusId : undefined}>
                {busy && doing === "submit" ? when === "now" ? "Starting…" : "Saving…" : when === "now" ? "Start now" : "Start the schedule"}
              </Button>
              {when !== "now" && (
                <Button busy={busy} disabled={!!missing} describedBy={missing ? statusId : undefined} onClick={() => void send("try", () => start(true))}>
                  {busy && doing === "try" ? "Starting…" : "Try it once"}
                </Button>
              )}
            </Toolbar>
          </JobSummary>
        </Columns>
      </form>
    </PanelPage>
  );
}
