import { useActionState, useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import { Link, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { pollSerially, SubmitButton, Switch, useAsyncAction } from "../components/ui";
import { api, request } from "../api";
import { PushControls } from "../components/PushControls";
import { InstallApp } from "../components/Pwa";
import { useDesk } from "../frame/DeskProvider";
import { chime } from "../lib/chime";
import { Button } from "../ui/button";
import { Portrait } from "./Hearth";
import { HobPicker, jobTaker } from "./HobPicker";
import { carriedJob } from "./newJobDraft";
import { botName } from "./presentation";
import { date, hearthApi, previewSchedule, type JobInput, type Prefs, type ScheduleRequest, type RoutineHistory } from "./model";
import { ScheduleHistory } from "./ScheduleHistory";
import { Icon } from "./Icon";
import { GitHubPanel } from "./GitHubPanel";
import { browserTimeZone, isTimeZone, timeZoneOrBrowser } from "./timezone";
import { cadenceOptions, deliveryFormats, ONCE_MAX_DAYS, routineFrequency, runLabel, scheduleRequest, scheduleSentence, scheduleSuggestions, scheduleZone, timingProblem, weekdays, zoneDate, zoneOptions, type ScheduleTimingForm } from "./schedule";
import { useScenerySettings } from "../features/scenery";
import { themePreferences, useHearthTheme, type ThemePreference } from "./hearthTheme";

const themeLabels: Record<ThemePreference, string> = { system: "System", light: "Light", dark: "Dark" };

// Long enough that typing the job does not ask the server for runs on every keystroke.
const PREVIEW_DELAY_MS = 500;

type RunsPreview = { key: string; runs?: string[]; error?: string };

export function GiveJob() {
  const { state, bots, team, mutate, setMessage } = useDesk();
  const nav = useNavigate();
  const [query] = useSearchParams();
  // New job carries its text here through router state, since it may be too private for an address.
  const carried = carriedJob(useLocation().state);
  const source = state.jobs?.find(
    (job) => job.id === query.get("from") && job.state === "delivered" && (!team || job.team === team.id),
  );
  // An example picked on the empty Schedules page fills the form.
  const example = scheduleSuggestions.find((suggestion) => suggestion.title === query.get("example"));
  const [title, setTitle] = useState(source?.title ?? example?.title ?? "");
  const [outcome, setOutcome] = useState(
    source
      ? state.demo
        ? source.outcome.replaceAll("[sample approval]", "").trim()
        : source.outcome
      : carried.text || example?.outcome || query.get("outcome") || "",
  );
  const [bot, setBot] = useState(
    source && bots.some((b) => b.id === source.bot && b.enabled) ? source.bot : carried.bot || query.get("bot") || "",
  );
  const [context, setContext] = useState("");
  const [files, setFiles] = useState(source?.formats ?? ["pdf"]);
  const [timing, setTiming] = useState<ScheduleTimingForm>(() => {
    const zone = scheduleZone(state.prefs.timezone);
    // New job's Schedule for later opens the builder with ?cadence=once; any cadence the builder offers can be asked for.
    const asked = cadenceOptions.find((option) => option.value === query.get("cadence") && (!option.sampleOnly || state.demo));
    return { cadence: asked?.value ?? example?.cadence ?? "daily", time: "06:30", date: zoneDate(zone, 1), days: [], zone };
  });
  const [changingZone, setChangingZone] = useState(false);
  const [runs, setRuns] = useState<RunsPreview>();
  const [extra, setExtra] = useState("");
  const [error, setError] = useState("");
  const [showInputs, setShowInputs] = useState(false);
  const [filename, setFilename] = useState("");
  const taker = jobTaker(bots, bot, team, state.notes);
  const choice = taker.bot;
  const payload: JobInput = {
    title: title.trim() || outcome.trim().split(/\n/)[0].slice(0, 76),
    outcome,
    ...taker,
    context: context || taker.context,
    formats: files,
  };
  const body = scheduleRequest(payload, timing);
  const problem = timingProblem(timing);
  const previewKey = choice && outcome.trim() && !problem ? JSON.stringify(body) : "";
  const running = useRef(false);
  const zonePicker = useRef<HTMLSelectElement>(null);
  const { pending: previewing, run: runPreview } = useAsyncAction();
  const [, save, saving] = useActionState(async () => {
    try {
      await mutate("schedules", body);
      setMessage("Schedule saved.");
      nav("/schedules");
    } catch (error) {
      setError((error as Error).message);
    } finally {
      running.current = false;
    }
  }, undefined);
  const busy = saving || previewing;

  useEffect(() => {
    if (!previewKey) return;
    let live = true;
    const timer = setTimeout(() => {
      previewSchedule(JSON.parse(previewKey) as ScheduleRequest).then(
        (preview) => live && setRuns({ key: previewKey, runs: preview.runs }),
        (error: Error) => live && setRuns({ key: previewKey, error: error.message }),
      );
    }, PREVIEW_DELAY_MS);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [previewKey]);

  // "Change" unmounts once pressed, so keyboard focus moves on to the picker that replaces it.
  useEffect(() => {
    if (changingZone) zonePicker.current?.focus();
  }, [changingZone]);

  function changeTiming(change: Partial<ScheduleTimingForm>) {
    setTiming({ ...timing, ...change });
    setExtra("");
    setError("");
  }

  function beginSave(event: FormEvent<HTMLFormElement>) {
    if (running.current || problem) {
      if (problem) setError(problem);
      event.preventDefault();
      return;
    }
    running.current = true;
    setError("");
  }

  function preview() {
    if (running.current) return;
    if (problem) {
      setError(problem);
      return;
    }
    running.current = true;
    setError("");
    runPreview(async () => {
      try {
        const schedule = await previewSchedule(body);
        setRuns({ key: JSON.stringify(body), runs: schedule.runs });
        const first = runLabel(schedule.runs[0], timing.zone, timing.cadence);
        setExtra(`First run: ${first}${timing.cadence === "quick" ? "" : ` at ${timing.time}`}, ${timing.zone} time.`);
      } catch (error) {
        setError((error as Error).message);
      } finally {
        running.current = false;
      }
    });
  }
  const addFile = async (f?: File) => {
    if (!f) return;
    setError("");
    if (f.size > 24000 || !/\.(txt|md|csv|json)$/i.test(f.name)) {
      setError("Choose a text, Markdown, JSON or CSV file under 24 KB.");
      return;
    }
    try {
      setContext(`${f.name}\n${await f.text()}`);
      setFilename(f.name);
    } catch {
      setError("Could not read the file");
    }
  };
  const toggleFormat = (format: string) =>
    setFiles(deliveryFormats.map((f) => f.value).filter((f) => (f === format) !== files.includes(f)));
  const saved = isTimeZone(state.prefs.timezone) ? state.prefs.timezone : "";
  const zoneOrigin =
    timing.zone === saved ? "from Settings" : timing.zone === browserTimeZone() ? "from this browser" : "chosen here";
  const who = choice ? botName(bots, choice) : "";
  const sentence = scheduleSentence({ who, title: title.trim(), form: timing, formats: files });
  const current = runs && runs.key === previewKey ? runs : undefined;
  return (
    <div className="hb-schedule-page">
      <form className="hb-schedule-builder" action={save} onSubmit={beginSave}>
        <div className="hb-sb-main">
          <nav className="hb-breadcrumb" aria-label="Breadcrumb">
            <Link to="/schedules">Schedules</Link>
            <span aria-hidden="true">/</span>
            <span>New schedule</span>
          </nav>
          <div className="hb-sb-intro">
            <h1>What should be ready when you return?</h1>
            {source && (
              <p>
                Drafted from <Link to={`/jobs/${encodeURIComponent(source.id)}`}>{source.title}</Link>. Edit the
                reusable steps and timing before saving.
              </p>
            )}
          </div>
          <section className="hb-sb-field">
            <label htmlFor="hb-outcome">The job</label>
            <textarea
              id="hb-outcome"
              required
              maxLength={12000}
              rows={3}
              placeholder="Summarise the support queue and flag anything that needs a reply today."
              aria-describedby="hb-outcome-hint"
              value={outcome}
              onChange={(e) => setOutcome(e.target.value)}
            />
            <div className="hb-sb-suggestions">
              <span id="hb-outcome-hint">Try:</span>
              {scheduleSuggestions.map((suggestion) => (
                <button
                  type="button"
                  className="hb-chip"
                  key={suggestion.title}
                  onClick={() => {
                    setTitle(suggestion.title);
                    setOutcome(suggestion.outcome);
                  }}
                >
                  {suggestion.title}
                </button>
              ))}
            </div>
            <div className="hb-sb-extras">
              <Button onClick={() => setShowInputs(!showInputs)}>
                <Icon name="plus" size={15} /> Add files or links
              </Button>
              {filename && <small>{filename}</small>}
              <details className="hb-sb-title">
                <summary>Job title (optional)</summary>
                <label className="sr-only" htmlFor="hb-title">
                  Title
                </label>
                <input id="hb-title" maxLength={180} value={title} onChange={(e) => setTitle(e.target.value)} />
              </details>
            </div>
            {showInputs && (
              <div className="hb-card stack">
                <label htmlFor="hb-input">Add a text or CSV file</label>
                <input
                  type="file"
                  id="hb-input"
                  accept=".txt,.md,.csv,.json"
                  onChange={(e) => void addFile(e.target.files?.[0])}
                />
                <label htmlFor="hb-context">Context or reference links</label>
                <textarea
                  id="hb-context"
                  maxLength={28000}
                  rows={2}
                  value={context}
                  onChange={(e) => setContext(e.target.value)}
                />
              </div>
            )}
          </section>
          <HobPicker bots={bots} value={bot} onChange={setBot} />
          <fieldset className="hb-sb-field hb-sb-when">
            <legend>When</legend>
            <div className="hb-sb-when-row">
              <div className="hb-sb-options">
                {cadenceOptions
                  .filter((option) => !option.sampleOnly || state.demo)
                  .map((option) => (
                    <label key={option.value} className="hb-sb-option">
                      <input
                        type="radio"
                        name="cadence"
                        value={option.value}
                        checked={timing.cadence === option.value}
                        onChange={() => changeTiming({ cadence: option.value })}
                      />
                      {timing.cadence === option.value && <Icon name="check" size={12} />}
                      {option.label}
                    </label>
                  ))}
              </div>
              {timing.cadence !== "quick" && (
                <div className="hb-sb-time">
                  <span aria-hidden="true">at</span>
                  <label className="sr-only" htmlFor="hb-time">
                    Time
                  </label>
                  <input
                    id="hb-time"
                    type="time"
                    required
                    value={timing.time}
                    onChange={(e) => changeTiming({ time: e.target.value })}
                  />
                </div>
              )}
            </div>
            {timing.cadence === "once" && (
              <div className="hb-sb-date">
                <label htmlFor="hb-date">Date</label>
                <input
                  id="hb-date"
                  type="date"
                  required
                  min={zoneDate(timing.zone)}
                  max={zoneDate(timing.zone, ONCE_MAX_DAYS)}
                  value={timing.date}
                  onChange={(e) => changeTiming({ date: e.target.value })}
                />
              </div>
            )}
            {timing.cadence === "custom" && (
              <div className="hb-sb-days" role="group" aria-labelledby="hb-days-label">
                <span id="hb-days-label">Days</span>
                {weekdays.map((w) => {
                  const on = timing.days.includes(w.day);
                  return (
                    <button
                      type="button"
                      className="hb-sb-option"
                      key={w.day}
                      aria-pressed={on}
                      aria-label={w.name}
                      onClick={() =>
                        changeTiming({ days: on ? timing.days.filter((d) => d !== w.day) : [...timing.days, w.day] })
                      }
                    >
                      {on && <Icon name="check" size={12} />}
                      {w.short}
                    </button>
                  );
                })}
              </div>
            )}
            {changingZone ? (
              <div className="hb-sb-zone-pick">
                <label htmlFor="hb-zone">Time zone</label>
                <select id="hb-zone" ref={zonePicker} value={timing.zone} onChange={(e) => changeTiming({ zone: e.target.value })}>
                  {zoneOptions(timing.zone).map((zone) => (
                    <option key={zone} value={zone}>
                      {zone}
                    </option>
                  ))}
                </select>
              </div>
            ) : (
              <p className="hb-sb-zone">
                <span className="sr-only">Time zone: </span>
                <span>{timing.zone}</span>
                <span> · {zoneOrigin} · </span>
                <button type="button" className="hb-text-btn" onClick={() => setChangingZone(true)}>
                  Change<span className="sr-only"> time zone</span>
                </button>
              </p>
            )}
          </fieldset>
          <fieldset className="hb-sb-field hb-sb-deliver">
            <legend>Deliver as</legend>
            <div className="hb-sb-pills">
              <span className="hb-sb-always">Inbox note, always</span>
              {deliveryFormats.map((format) => (
                <button
                  type="button"
                  className={`hb-sb-option${format.value === "md" ? "" : " mono"}`}
                  key={format.value}
                  aria-pressed={files.includes(format.value)}
                  onClick={() => toggleFormat(format.value)}
                >
                  {files.includes(format.value) && <Icon name="check" size={12} />}
                  {format.label}
                </button>
              ))}
            </div>
            <small>Files are attached to the note and saved to your library.</small>
          </fieldset>
          {state.demo && (
            <details className="hb-sb-samples">
              <summary>Sample jobs</summary>
              <div className="hb-actions">
                <Button
                  onClick={() => {
                    setTitle("Morning workshop brief");
                    setOutcome("Summarise the sample support queue and give me the next steps.");
                  }}
                >
                  Use sample brief
                </Button>
                <Button
                  onClick={() => {
                    setTitle("Check the orchard notebook");
                    setOutcome("Check the notebook for changed dates. [sample approval]");
                    setBot("fern");
                  }}
                >
                  Try an approval
                </Button>
              </div>
            </details>
          )}
        </div>
        <aside className="hb-sb-aside" aria-labelledby="hb-summary-title">
          <div className="hb-sb-summary">
            <h2 id="hb-summary-title" className="hb-eyebrow">
              Summary
            </h2>
            <h3>{payload.title || "Your new schedule"}</h3>
            <p className="hb-sb-sentence">
              {sentence.map((part, i) => (part.strong ? <b key={i}>{part.text}</b> : part.text))}
            </p>
            <h4>Next runs</h4>
            {current?.runs ? (
              <ul className="hb-sb-runs">
                {current.runs.map((at, i, runs) => (
                  <li key={at} className="hb-sb-run">
                    <time dateTime={at}>{runLabel(at, timing.zone, timing.cadence, runs[i - 1])}</time>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="hb-sb-runs-note" id="hb-runs-note">
                {current?.error ||
                  problem ||
                  (!outcome.trim() ? "Describe the job to see when it runs." : "Working out the next runs…")}
              </p>
            )}
            <p className="hb-sb-permission">
              {choice ? <Portrait bot={choice} size={20} /> : <Icon name="lock" size={16} />}
              <span>
                {who || "Your hob"} asks before opening a source for the first time or taking an action that needs
                approval.
              </span>
            </p>
            {extra && <p role="status">{extra}</p>}
            {error && (
              <div role="alert" className="hb-notice">
                {error}
              </div>
            )}
            <div className="hb-sb-submit">
              <button
                className="hb-btn"
                type="button"
                onClick={preview}
                disabled={busy || !!problem}
                aria-describedby={problem ? "hb-runs-note" : undefined}
                aria-busy={previewing}
              >
                Preview first run
              </button>
              <SubmitButton
                className="hb-btn primary"
                busy={saving}
                disabled={previewing || !choice || !!problem}
                aria-describedby={problem ? "hb-runs-note" : undefined}
                pendingLabel="Saving…"
              >
                Create schedule
              </SubmitButton>
              <small>Pause or edit any time from Schedules.</small>
            </div>
          </div>
        </aside>
      </form>
    </div>
  );
}

const routineHistoryPollMs = 30_000;

export function Schedules() {
  const { state, team, bots, mutate, setMessage } = useDesk();
  const workspaceZone = scheduleZone(state.prefs.timezone);
  const [histories, setHistories] = useState<RoutineHistory[]>([]);
  const [historyError, setHistoryError] = useState(false);
  // Routine history changes at most once per run, so it polls slowly, one read at a time.
  useEffect(() => {
    const controller = new AbortController();
    const stop = pollSerially(async () => {
      try {
        setHistories(await request<RoutineHistory[]>("/v1/hearth/routine-history", { signal: controller.signal }));
        setHistoryError(false);
      } catch {
        if (!controller.signal.aborted) {
          setHistories([]);
          setHistoryError(true);
        }
      }
    }, routineHistoryPollMs);
    return () => {
      stop();
      controller.abort();
    };
  }, []);
  const botRoutines = histories.filter(row => row.source === "bot" && (!team || !row.team || row.team === team.id));

  const { run } = useAsyncAction();
  function acts(section: string, id: string, action: string) {
    run(async () => {
      try {
        await mutate(`${section}/${encodeURIComponent(id)}`, { action });
        setMessage(action === "run" ? "Run queued" : action === "check" ? "Check complete" : "Saved");
      } catch (error) {
        setMessage((error as Error).message);
      }
    });
  }
  function toggleHeartbeat() {
    run(async () => {
      try {
        await mutate("heartbeat", { paused: !state.prefs.checksPaused });
      } catch (error) {
        setMessage((error as Error).message);
      }
    });
  }
  function sample(value: string) {
    run(async () => {
      try {
        await mutate("sample", { value });
        setMessage(value === "failure" ? "Sample source now reports failure." : "Sample source is healthy.");
      } catch (error) {
        console.error(error);
      }
    });
  }
  const next = (state.monitors || [])
    .filter((m) => !m.paused && (!team || m.team === team.id))
    .map((m) => m.next)
    .sort()[0];
  const scheduleList = (state.schedules || []).filter((a) => !team || a.team === team.id);
  const hearthHistories = new Map(histories.filter(row => row.source === "hearth").map(row => [row.id, row]));
  // Older runs can outlive their jobs, which the workspace prunes; only link to jobs still kept.
  const keptJobs = new Set((state.jobs || []).map((j) => j.id));
  const nextRun = scheduleList
    .filter((s) => !s.paused && !s.completed)
    .map((s) => s.next)
    .concat(botRoutines.filter(row => !row.paused && row.nextRun).map(row => row.nextRun!))
    .sort()[0];
  return (
    <div className="hb-page hb-schedules">
      <h1>A rhythm for your Hobs.</h1>
      <p>Recurring jobs run on their schedule. The heartbeat checks for work that needs another look.</p>
      <div className="hb-schedule-toolbar">
        <p>{nextRun ? `Next run · ${date(nextRun)}` : "No upcoming runs"}</p>
        <Link className="hb-btn primary" to="/schedules/new">
          <Icon name="plus" size={15} /> New schedule
        </Link>
      </div>
      {!!scheduleList.length && <section className="hb-table hb-schedule-table" aria-label="Recurring jobs">
        <div className="hb-table-head" aria-hidden="true">
          <span>Job</span>
          <span>When</span>
          <span>Next run</span>
          <span>Status</span>
          <span />
        </div>
        {scheduleList.map((a) => (
          <div className="hb-table-row" key={a.id}>
            <div>
              <b>{a.title}</b>
              <small>
                {botName(bots, a.bot)} · Hearth schedule{hearthHistories.get(a.id)?.owner && ` · ${hearthHistories.get(a.id)?.owner}`} · {(a.formats || []).map((f) => f.toUpperCase()).join(" / ") || "Inbox report"}
              </small>
            </div>
            <span className="hb-schedule-frequency">{routineFrequency(a, workspaceZone)}</span>
            <span>{a.paused || a.completed ? "—" : date(a.next)}</span>
            <span className="hb-version-label">{a.paused ? "Paused" : a.status || "Active"}</span>
            <div className="hb-actions">
              {a.last && (
                <Link className="hb-text-btn" to={`/jobs/${encodeURIComponent(a.last)}`}>
                  Last job
                </Link>
              )}
              <Button onClick={() => acts("schedules", a.id, "run")}>Run now</Button>
              <Button onClick={() => acts("schedules", a.id, a.paused ? "resume" : "pause")}>
                {a.paused ? "Resume" : "Pause"}
              </Button>
            </div>
            {/* The server lists runs newest first, so unlike monitor checks this stays as it comes. */}
            <ScheduleHistory history={hearthHistories.get(a.id)?.history ?? a.history} keptJobs={keptJobs} />
          </div>
        ))}
      </section>}

      {historyError && <p role="status">Routine history is unavailable. Try again shortly.</p>}
      {!!botRoutines.length && <section className="hb-table hb-schedule-table" aria-label="Bot routines">
        <h2>Bot routines</h2>
        {botRoutines.map(row => (
          <div className="hb-table-row" key={row.id}>
            <div><b>{row.title}</b><small>{botName(bots, row.bot)} · {row.owner}</small></div>
            <span>{row.schedule} · {row.timezone}</span>
            <span>{row.paused || !row.nextRun ? "—" : date(row.nextRun)}</span>
            <span className="hb-version-label">{row.paused ? "Paused" : "Active"}</span>
            <Link className="hb-text-btn" to={`/bots/${encodeURIComponent(row.bot)}`}>Open hob</Link>
            <ScheduleHistory history={row.history} keptJobs={keptJobs} />
          </div>
        ))}
      </section>}
      {!scheduleList.length && (
        <section className="hb-schedule-examples" aria-labelledby="hb-schedule-examples">
          <h2 id="hb-schedule-examples">Start with an example</h2>
          <ul>
            {scheduleSuggestions.map((suggestion) => (
              <li key={suggestion.title}>
                <b>{suggestion.title}</b>
                <p>{suggestion.outcome}</p>
                <Link className="hb-btn" to={`/schedules/new?example=${encodeURIComponent(suggestion.title)}`} aria-label={`Use ${suggestion.title}`}>
                  Use this
                </Link>
              </li>
            ))}
          </ul>
        </section>
      )}
      {/* Until there is a schedule, how the heartbeat and quiet hours work is one click away rather than in the way. */}
      <AboutSchedules folded={!scheduleList.length}>
      <div className="hb-schedule-spread">
        <section className="hb-form-aside">
          <h2>The Hearth’s heartbeat</h2>
          <p>A light check-in. Your hobs pick up work when there’s something to do.</p>
          <p className="hb-health">
            <Icon name="pulse" size={17} /> Last heartbeat · {date(state.last)}
          </p>
          <p>{state.prefs.checksPaused ? "Automatic source checks paused." : next ? `Next source check · ${date(next)}` : "No sources to check yet"}</p>
          <div className="hb-actions">
            <Button onClick={toggleHeartbeat}>
              {state.prefs.checksPaused ? "Resume automatic source checks" : "Pause automatic source checks"}
            </Button>
          </div>
        </section>
        <section className="hb-schedule-quiet">
          <h2>Quiet doesn’t mean stopped</h2>
          <p>
            Jobs and check-ins continue overnight. Quiet hours hold browser alerts while finished work goes straight to
            your Inbox.
          </p>
          <p>
            Pausing a schedule stops future runs. An already-running job keeps going unless you stop it from its record.
          </p>
          <Link className="hb-btn" to="/settings/delivery">
            Settings <Icon name="arrow" size={15} />
          </Link>
        </section>
      </div>
      </AboutSchedules>
      <div className="hb-schedule-toolbar hb-monitor-heading">
        <h2>Standing briefs</h2>
        <Link className="hb-btn" to="/schedules/monitor">
          <Icon name="plus" size={15} /> Add a monitor
        </Link>
      </div>
      {(state.monitors || [])
        .filter((a) => !team || a.team === team.id)
        .map((a) => (
          <article key={a.id} className="hb-card stack">
            <div className="hb-byline">
              <h3>{a.name}</h3>
              <span>
                {a.paused ? "Paused" : "Active"} · {botName(bots, a.bot)}
              </span>
            </div>
            <p>
              {a.status || "Waiting for the first check"} · Last {date(a.last)} · Next {date(a.next)}
            </p>
            <details>
              <summary>Saved procedure</summary>
              <p>
                {a.protocol === "form" ? `Run ${a.readAction} on` : "GET"} {a.url}; observe <code>{a.field}</code>
                {a.match ? ` for “${a.match}”` : " for changes"} every {a.interval} min.
              </p>
              {a.fixUrl && <p>When matched, POST to {a.fixUrl} and verify the field again.</p>}
              {a.investigation && <p>On a match: {a.investigation}</p>}
            </details>
            {!!a.history?.length && (
              <details>
                <summary>Check history</summary>
                <ul className="hb-joblist">
                  {[...a.history].reverse().map((h) => (
                    <li key={h.at}>
                      {date(h.at)} · {h.status}
                    </li>
                  ))}
                </ul>
              </details>
            )}
            <div className="hb-actions">
              <Button onClick={() => acts("monitors", a.id, "check")}>Check now</Button>
              <Button onClick={() => acts("monitors", a.id, a.paused ? "resume" : "pause")}>
                {a.paused ? "Resume" : "Pause"}
              </Button>
              <Button
                onClick={() => {
                  if (window.confirm("Remove this monitor and its stored credential?"))
                    acts("monitors", a.id, "delete");
                }}
              >
                Remove
              </Button>
            </div>
          </article>
        ))}
      {!state.monitors?.length && <p className="hb-empty">No standing briefs yet.</p>}
      {state.demo && (
        <div className="hb-card stack">
          <h3>Test source</h3>
          <p>Change the sample status, then use Check now on a saved monitor.</p>
          <div className="hb-actions">
            <Button onClick={() => sample("failure")}>Simulate a failure</Button>
            <Button onClick={() => sample("healthy")}>Reset sample state</Button>
          </div>
        </div>
      )}
    </div>
  );
}

export function MonitorForm() {
  const { state, team, bots, mutate, setMessage } = useDesk();
  const nav = useNavigate();
  const [query] = useSearchParams();
  const [fields, setFields] = useState({
    name: "",
    bot: query.get("bot") || bots.find((b) => b.enabled)?.id || "",
    url: "",
    header: "Authorization",
    protocol: "",
    readAction: "",
    fixAction: "",
    investigation: "",
    identifier: "",
    field: "status",
    match: "",
    key: "",
    fixUrl: "",
    fixBody: "{}",
    interval: 15,
    consent: false,
  });
  const [fix, setFix] = useState(false);
  const [error, setError] = useState("");
  const [read, setRead] = useState("");
  useEffect(() => {
    if (!fields.bot && bots.length) setFields((f) => ({ ...f, bot: bots.find((b) => b.enabled)?.id || "" }));
  }, [bots, fields.bot]);
  const set = (n: string, v: string | number | boolean) => {
    setFields((f) => ({ ...f, [n]: v, consent: n === "consent" ? Boolean(v) : false }));
    setRead("");
  };
  const running = useRef(false);
  const { pending: testing, run: runTest } = useAsyncAction();
  const payload = {
    ...fields,
    team: team?.id || "",
    fixUrl: fix ? fields.fixUrl : "",
    fixBody: fix ? fields.fixBody : "",
  };
  const [, save, saving] = useActionState(async () => {
    try {
      await mutate("monitors", payload);
      setMessage("Monitor saved. The Hearth will check it in the background.");
      nav("/schedules");
    } catch (error) {
      setError((error as Error).message);
    } finally {
      running.current = false;
    }
  }, undefined);
  const busy = saving || testing;

  function beginSave(event: FormEvent<HTMLFormElement>) {
    if (running.current) {
      event.preventDefault();
      return;
    }
    running.current = true;
    setError("");
  }

  function test() {
    if (running.current) return;
    running.current = true;
    setError("");
    runTest(async () => {
      try {
        const result = await hearthApi.post<{ value: string }>("test-monitor", payload);
        setRead(`Read-only check succeeded: ${result.value}`);
      } catch (error) {
        setError((error as Error).message);
      } finally {
        running.current = false;
      }
    });
  }
  return (
    <div className="hb-page">
      <Link to="/schedules">← Schedules</Link>
      <div className="hb-eyebrow">Connect a source</div>
      <h1>Keep an eye on something.</h1>
      <p>Give a hob a standing brief. Unchanged checks stay quiet.</p>
      <form className="hb-card stack hb-form-narrow" action={save} onSubmit={beginSave}>
        {state.demo && (
          <Button
            onClick={() => {
              setFields((f) => ({
                ...f,
                name: "Provisioning watch",
                url: "sample://status",
                field: "status",
                match: "failure",
                fixUrl: "sample://reset",
                fixBody: "{}",
                consent: false,
              }));
              setRead("");
            }}
          >
            Fill sample connection
          </Button>
        )}
        {!state.demo && <p>Allowed API hosts: {state.hosts?.join(", ") || "none configured"}</p>}
        <label>
          Monitor name
          <input required value={fields.name} onChange={(e) => set("name", e.target.value)} />
        </label>
        <label>
          Hob
          <select value={fields.bot} onChange={(e) => set("bot", e.target.value)}>
            {bots
              .filter((b) => b.enabled)
              .map((b) => (
                <option key={b.id} value={b.id}>
                  {b.display_name}
                </option>
              ))}
          </select>
        </label>
        <label>
          Read endpoint
          <input
            required
            placeholder="https://service.example/api/status"
            value={fields.url}
            onChange={(e) => set("url", e.target.value)}
          />
        </label>
        {!state.demo && (
          <label>
            API format
            <select value={fields.protocol} onChange={(e) => set("protocol", e.target.value)}>
              <option value="">JSON over HTTPS</option>
              <option value="form">Form actions · WHMCS-style</option>
            </select>
          </label>
        )}
        <div className="hb-toolbar">
          {fields.protocol === "form" ? (
            <>
              <label>
                Read action
                <input required value={fields.readAction} onChange={(e) => set("readAction", e.target.value)} />
              </label>
              <label>
                Identifier
                <input
                  required
                  autoComplete="off"
                  value={fields.identifier}
                  onChange={(e) => set("identifier", e.target.value)}
                />
              </label>
            </>
          ) : (
            <label>
              Credential header
              <select value={fields.header} onChange={(e) => set("header", e.target.value)}>
                <option>Authorization</option>
                <option>X-API-Key</option>
              </select>
            </label>
          )}
          <label>
            Key or token
            <input type="password" autoComplete="off" value={fields.key} onChange={(e) => set("key", e.target.value)} />
          </label>
        </div>
        <div className="hb-toolbar">
          <label>
            JSON field to watch
            <input required value={fields.field} onChange={(e) => set("field", e.target.value)} />
          </label>
          <label>
            Match value (optional)
            <input
              value={fields.match}
              onChange={(e) => set("match", e.target.value)}
              placeholder="Watch all changes"
            />
          </label>
          <label>
            Check every (minutes)
            <input
              type="number"
              min={1}
              max={1440}
              value={fields.interval}
              onChange={(e) => set("interval", Number(e.target.value))}
            />
          </label>
        </div>
        <label className="hb-check">
          <input
            type="checkbox"
            checked={fix}
            onChange={(e) => {
              setFix(e.target.checked);
              set("consent", false);
            }}
          />{" "}
          Apply a specific fix on a match
        </label>
        {fix ? (
          <>
            <label>
              Fix endpoint (POST)
              <input required value={fields.fixUrl} onChange={(e) => set("fixUrl", e.target.value)} />
            </label>
            {fields.protocol === "form" && (
              <label>
                Fix action
                <input required value={fields.fixAction} onChange={(e) => set("fixAction", e.target.value)} />
              </label>
            )}
            <label>
              JSON request
              <textarea rows={2} value={fields.fixBody} onChange={(e) => set("fixBody", e.target.value)} />
            </label>
            <label className="hb-check">
              <input
                type="checkbox"
                required
                checked={fields.consent}
                onChange={(e) => set("consent", e.target.checked)}
              />{" "}
              On a match, run this exact action once and check the result.
            </label>
          </>
        ) : (
          <label>
            Investigation to assign on a match (optional)
            <textarea
              rows={3}
              maxLength={2000}
              value={fields.investigation}
              onChange={(e) => set("investigation", e.target.value)}
            />
          </label>
        )}
        {error && (
          <p className="hb-notice" role="alert">
            {error}
          </p>
        )}
        {read && <p role="status">{read}</p>}
        <div className="hb-actions">
          <button className="hb-btn " type="button" onClick={test} disabled={busy} aria-busy={testing}>
            Test read-only check
          </button>
          <SubmitButton className="hb-btn primary" busy={saving} disabled={testing} pendingLabel="Save standing brief">
            Save standing brief
          </SubmitButton>
        </div>
      </form>
    </div>
  );
}

const defaultQuietHours = { quietStart: "22:00", quietEnd: "07:00" };

export function Settings() {
  const { state, user, bots, team, mutate, setMessage, debug, setDebug, showDailyBrief, setShowDailyBrief } = useDesk();
  const theme = useHearthTheme(), scenery = useScenerySettings();
  const [prefs, setPrefs] = useState<Prefs>(() => ({ ...state.prefs, timezone: timeZoneOrBrowser(state.prefs.timezone) }));
  const change = (key: keyof Prefs, value: string | boolean) => setPrefs((p) => ({ ...p, [key]: value }));
  const submitting = useRef(false);
  const [, save, saving] = useActionState(async () => {
    try {
      await mutate("settings", prefs);
      setMessage("Preferences saved.");
    } catch (error) {
      setMessage((error as Error).message);
    } finally {
      submitting.current = false;
    }
  }, undefined);
  const { run: runAccount } = useAsyncAction();
  const { run: runSound } = useAsyncAction();

  function beginSave(event: FormEvent<HTMLFormElement>) {
    if (submitting.current) {
      event.preventDefault();
      return;
    }
    submitting.current = true;
  }

  function switchTo(as: string) {
    runAccount(async () => {
      try {
        await request(`/v1/sample-account?as=${encodeURIComponent(as)}`, { method: "POST" });
        window.location.reload();
      } catch (error) {
        setMessage((error as Error).message);
      }
    });
  }

  function signOut() {
    runAccount(async () => {
      try {
        await apiLogout();
      } catch (error) {
        console.error(error);
      }
    });
  }

  function playSound() {
    runSound(chime);
  }
  const quietHours = !!(prefs.quietStart || prefs.quietEnd);
  // Older browsers (Safari before 15.4) can't list timezones; they keep the text field.
  const timezones = useMemo(() => {
    if (typeof Intl.supportedValuesOf !== "function") return undefined;
    // The list leaves out UTC, and saved or chosen zones may be aliases; adding only those keeps the order steady for arrow keys.
    const zones = Intl.supportedValuesOf("timeZone");
    return [...new Set(["UTC", state.prefs.timezone, prefs.timezone].filter(zone => zone && !zones.includes(zone))), ...zones];
  }, [state.prefs.timezone, prefs.timezone]);
  const deliveries = (state.deliveries || []).filter((d) => !d.archived && (!team || d.team === team.id)).slice(0, 2);
  return (
    <div className="hb-page hb-delivery-settings">
      <h1>Settings</h1>
      <p>Choose how Hob delivers reminders and what appears in chat. <Link to="/settings/system">System settings →</Link></p>
      <label className="hb-check hb-chat-preference">
        <input type="checkbox" checked={showDailyBrief} onChange={(e) => setShowDailyBrief(e.target.checked)} aria-describedby="brief-description" />
        <span>Show the Today panel<small id="brief-description">Keep what needs you, today’s deliveries, calendar and coming-up runs beside the main chat.</small></span>
      </label>
      <label className="hb-check hb-chat-preference">
        <input type="checkbox" checked={debug} onChange={(e) => setDebug(e.target.checked)} aria-describedby="activity-description" />
        <span>Show tool activity in chat<small id="activity-description">See the steps your helpers take as they work.</small></span>
      </label>
      <fieldset className="hb-appearance" aria-describedby="appearance-description">
        <legend>Appearance</legend>
        <small id="appearance-description">System follows this device. Saved in this browser.</small>
        <div className="hb-segmented">
          {themePreferences.map((option) => (
            <label key={option}>
              <input type="radio" name="hob-theme" value={option} checked={theme.preference === option} onChange={() => theme.setPreference(option)} />
              {themeLabels[option]}
            </label>
          ))}
        </div>
      </fieldset>
      <label className="hb-check hb-chat-preference">
        <input type="checkbox" checked={scenery.followClock} onChange={(e) => scenery.setFollowClock(e.target.checked)} aria-describedby="clock-description" />
        <span>Follow my time of day<small id="clock-description">Rough sunrise and sunset for your time zone.</small></span>
      </label>
      <label className="hb-check hb-chat-preference">
        <input type="checkbox" checked={scenery.moving} onChange={(e) => scenery.setMoving(e.target.checked)} aria-describedby="motion-description" />
        <span>Let the house move<small id="motion-description">Smoke, windows, trees and clouds.</small></span>
      </label>
      <div className="hb-settings-spread">
        <div>
          <form className="hb-settings-form" action={save} onSubmit={beginSave}>
            <h2>Delivery and quiet hours</h2>
            <section className="hb-pref-line">
              <div>
                <strong>In-app Inbox</strong>
                <p>Every file and decision stays here.</p>
              </div>
              <span>Always on</span>
            </section>
            <section className="hb-pref-line">
              <div>
                <strong id="push-label">Push notifications</strong>
                <p>Notify this device when a job needs attention.</p>
              </div>
              {state.demo ? <span>Sample</span> : <PushControls userId={user} labelledBy="push-label" />}
            </section>
            <section className="hb-pref-line hb-timezone-line">
              <div>
                <strong id="timezone-label">Time zone</strong>
                <p id="timezone-description">Schedules and quiet hours follow this zone.</p>
              </div>
              {timezones ? <select required aria-labelledby="timezone-label" aria-describedby="timezone-description" value={prefs.timezone} onChange={(e) => change("timezone", e.target.value)}>
                {timezones.map((timezone) => <option key={timezone} value={timezone}>{timezone}</option>)}
              </select> : <input required aria-labelledby="timezone-label" aria-describedby="timezone-description" value={prefs.timezone} onChange={(e) => change("timezone", e.target.value)} />}
            </section>
            <section className="hb-pref-line">
              <div>
                <strong id="quiet-hours-label">Quiet hours</strong>
                <p>Hold browser alerts, delivery sounds and Telegram task notices while work continues.</p>
              </div>
              <Switch aria-labelledby="quiet-hours-label" checked={quietHours} onChange={(on) => setPrefs((p) => ({ ...p, ...(on ? defaultQuietHours : { quietStart: "", quietEnd: "" }) }))} />
            </section>
            <div className="hb-form-aside hb-quiet-fields">
              {quietHours && <div className="hb-toolbar">
                <label>
                  Quiet from
                  <input type="time" value={prefs.quietStart} onChange={(e) => change("quietStart", e.target.value)} />
                </label>
                <label>
                  Quiet until
                  <input type="time" value={prefs.quietEnd} onChange={(e) => change("quietEnd", e.target.value)} />
                </label>
              </div>}
              <label className="hb-check">
                <input type="checkbox" checked={prefs.sound} onChange={(e) => change("sound", e.target.checked)} /> Play
                a soft sound for new deliveries
              </label>
            </div>
            <div className="hb-actions">
              <SubmitButton className="hb-btn primary" busy={saving} pendingLabel="Save preferences">
                Save preferences
              </SubmitButton>
              <Button onClick={playSound}>Play sample sound</Button>
            </div>
          </form>
          <section className="hb-account-section">
            <div className="hb-schedule-toolbar">
              <h2>Account &amp; device</h2>
              <Link className="hb-text-btn" to="/schedules">
                Schedules <Icon name="arrow" size={15} />
              </Link>
            </div>
            <GitHubPanel key={user} demo={state.demo} />
            {state.demo ? (
              <>
                <p>Switch sample accounts to test restricted report sharing.</p>
                <div className="hb-actions">
                  <Button onClick={() => switchTo("james")}>Use sample owner</Button>
                  <Button onClick={() => switchTo("reviewer")}>Use sample reviewer</Button>
                </div>
              </>
            ) : (
              <>
                <InstallApp />
                <Link to="/learned">Review learned proposals →</Link>
                <Button onClick={signOut}>Sign out</Button>
              </>
            )}
          </section>
        </div>
        <aside className="hb-card stack hb-delivery-preview">
          <div className="hb-eyebrow">Inbox</div>
          <h2>Latest deliveries</h2>
          {deliveries.length ? (
            <ul>
              {deliveries.map((d) => (
                <li key={d.id}>
                  <Link to={`/inbox/${encodeURIComponent(d.id)}`}>
                    <strong>{d.title}</strong>
                    <small>
                      {botName(bots, d.bot)} · {d.kind === "result" ? "Report" : "Update"}
                    </small>
                  </Link>
                </li>
              ))}
            </ul>
          ) : (
            <p>New work will appear in the Inbox when a hob delivers it.</p>
          )}
          <div>
            <Link className="hb-btn primary" to="/inbox">
              Open your Inbox <Icon name="arrow" size={15} />
            </Link>
          </div>
        </aside>
      </div>
    </div>
  );
}
async function apiLogout(){await api.logout();window.location.reload()}

function AboutSchedules({ folded, children }: { folded: boolean; children: ReactNode }) {
  return folded ? <details className="hb-schedule-about"><summary>How the heartbeat and quiet hours work</summary>{children}</details> : children;
}
