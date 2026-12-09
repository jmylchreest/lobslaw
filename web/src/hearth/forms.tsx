import { useActionState, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { SubmitButton, Switch, useAsyncAction } from "../components/ui";
import { api, request } from "../api";
import { PushControls } from "../components/PushControls";
import { InstallApp } from "../components/Pwa";
import { Button, chime, useDesk } from "./Hearth";
import { botName } from "./presentation";
import { date, hearthApi, type JobInput, type Prefs, type Routine } from "./model";
import { Icon } from "./Icon";
import { GitHubPanel } from "./GitHubPanel";

const scheduleBlueprints = [
  {
    title: "Morning brief",
    description: "See today's priorities, deadlines and blockers at a glance.",
    outcome: "Prepare a short morning brief: today's commitments and deadlines, up to three priorities, and anything that needs my attention.",
    cadence: "weekdays",
    time: "08:00",
  },
  {
    title: "Weekly review",
    description: "Review last week's progress and decide what to carry forward.",
    outcome: "Summarize last week's completed work, unresolved items and blockers. Suggest up to three priorities for the coming week.",
    cadence: "weekly",
    time: "09:00",
  },
  {
    title: "Evening wind-down",
    description: "Close out the day and pick a first step for tomorrow.",
    outcome: "Summarize what was completed today, identify anything to carry forward, and suggest one useful first step for tomorrow.",
    cadence: "daily",
    time: "18:00",
  },
];

function formatFirstRun(next: string, zone: string) {
  const instant = new Date(next);
  const options: Intl.DateTimeFormatOptions = {
    weekday: "short", month: "short", day: "numeric", hour: "numeric", minute: "2-digit", timeZone: zone,
  };
  try {
    return `First run: ${instant.toLocaleString([], options)} (${zone})`;
  } catch {
    // The server can know a newer IANA zone than the browser.
    return `First run: ${instant.toLocaleString([], { ...options, timeZone: "UTC" })} (UTC)`;
  }
}

export function GiveJob() {
  const { state, bots, team, mutate, setMessage } = useDesk();
  const nav = useNavigate();
  const [query] = useSearchParams();
  const source = state.jobs?.find(
    (job) => job.id === query.get("from") && job.state === "delivered" && (!team || job.team === team.id),
  );
  const [title, setTitle] = useState(source?.title ?? "");
  const [outcome, setOutcome] = useState(
    source
      ? state.demo
        ? source.outcome.replaceAll("[sample approval]", "").trim()
        : source.outcome
      : query.get("outcome") || "",
  );
  const [bot, setBot] = useState(
    source && bots.some((b) => b.id === source.bot && b.enabled) ? source.bot : query.get("bot") || "",
  );
  const [context, setContext] = useState("");
  const [files, setFiles] = useState(source?.formats ?? ["pdf", "csv"]);
  const [cadence, setCadence] = useState("daily");
  const [time, setTime] = useState("06:30");
  const [zone, setZone] = useState(state.prefs.timezone);
  const [firstRun, setFirstRun] = useState<{ draft: string; next: string }>();
  const [error, setError] = useState("");
  const [showInputs, setShowInputs] = useState(false);
  const [filename, setFilename] = useState("");
  const [blueprint, setBlueprint] = useState("");
  const choice = bot || bots.find((b) => b.enabled && b.is_coordinator)?.id || bots.find((b) => b.enabled)?.id || "";
  const payload: JobInput = {
    title: title.trim() || outcome.trim().split(/\n/)[0].slice(0, 76),
    outcome,
    bot: choice,
    team: team?.id || bots.find((b) => b.id === choice)?.group_id || "",
    context: context || state.notes?.[choice] || "",
    formats: files,
  };
  const schedule = { ...payload, cadence, time, timezone: zone };
  const draft = JSON.stringify(schedule);
  const previewNext = firstRun?.draft === draft ? firstRun.next : "";
  const hasUpcomingPreview = () => Date.parse(previewNext) > Date.now();
  const previewRequired = !!blueprint && !hasUpcomingPreview();
  const previewText = hasUpcomingPreview() ? formatFirstRun(previewNext, cadence === "quick" ? "UTC" : zone) : "";
  const running = useRef(false);
  const { pending: previewing, run: runPreview } = useAsyncAction();
  const [, save, saving] = useActionState(async () => {
    try {
      if (blueprint && !hasUpcomingPreview()) {
        setError("Preview the first run again before creating this schedule.");
        return;
      }
      await mutate("schedules", schedule);
      setMessage("Recurring schedule saved.");
      nav("/schedules");
    } catch (error) {
      setError((error as Error).message);
    } finally {
      running.current = false;
    }
  }, undefined);
  const busy = saving || previewing;

  function beginSave(event: FormEvent<HTMLFormElement>) {
    if (running.current) {
      event.preventDefault();
      return;
    }
    running.current = true;
    setError("");
  }

  function preview() {
    if (running.current || !choice) return;
    running.current = true;
    setError("");
    setFirstRun(undefined);
    runPreview(async () => {
      try {
        const result = await hearthApi.post<Routine>("preview-schedule", schedule);
        setFirstRun({ draft, next: result.next });
      } catch (error) {
        setError((error as Error).message);
      } finally {
        running.current = false;
      }
    });
  }
  function loadBlueprint(template: (typeof scheduleBlueprints)[number]) {
    setBlueprint(template.title);
    setTitle(template.title);
    setOutcome([
      template.outcome,
      "Use the supplied context, available workshop activity, and any read-only sources specified for this job. Say what information is missing instead of guessing. Report in the Inbox only; do not change external records or contact anyone.",
    ].join("\n\n"));
    setCadence(template.cadence);
    setTime(template.time);
    setFiles([]);
    setFirstRun(undefined);
    setError("");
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
  return (
    <div className="hb-page hb-create-job">
      <nav className="hb-breadcrumb" aria-label="Breadcrumb">
        <Link to="/schedules">
          <Icon name="back" size={16} /> Schedules
        </Link>
        <span>/</span>
        <span>New schedule</span>
      </nav>
      <h1>Set up recurring work.</h1>
      <p>Tell Hob what to do on a schedule. You can also ask about recurring work in your main chat.</p>
      {source && (
        <p>
          Drafted from <Link to={`/jobs/${encodeURIComponent(source.id)}`}>{source.title}</Link>. Edit the reusable
          steps and timing before saving.
        </p>
      )}
      {!source && !query.get("outcome") && (
        <section className="hb-blueprints" aria-labelledby="hb-blueprints-heading">
          <h2 id="hb-blueprints-heading">Automation blueprints</h2>
          <p>Choose a starting point for the job and timing, then edit the draft and preview its first run.</p>
          <ul>
            {scheduleBlueprints.map((template) => (
              <li key={template.title}>
                <button
                  type="button"
                  className="hb-btn"
                  aria-pressed={blueprint === template.title}
                  disabled={busy}
                  onClick={() => loadBlueprint(template)}
                >
                  {template.title}
                </button>
                <p>{template.description}</p>
              </li>
            ))}
          </ul>
        </section>
      )}
      <div className="hb-form-layout">
        <form className="hb-job-form" action={save} onSubmit={beginSave}>
          <section className="hb-field">
            <label htmlFor="hb-outcome">The job</label>
            <textarea
              id="hb-outcome"
              required
              maxLength={12000}
              rows={2}
              placeholder="What should be ready when you return?"
              value={outcome}
              onChange={(e) => setOutcome(e.target.value)}
            />
            <small>Be specific about the result you want, not every step.</small>
          </section>
          <section className="hb-field hb-source-field">
            <div className="hb-actions">
              <Button onClick={() => setShowInputs(!showInputs)}>
                <Icon name="plus" size={15} /> Add files or links
              </Button>
              {filename && <small>{filename}</small>}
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
          <section className="hb-field">
            <label htmlFor="hb-assignee">Who should take it?</label>
            <select id="hb-assignee" value={bot} onChange={(e) => setBot(e.target.value)}>
              <option value="">Let the Hobs choose</option>
              {bots
                .filter((b) => b.enabled)
                .map((b) => (
                  <option value={b.id} key={b.id}>
                    {b.display_name}
                  </option>
                ))}
            </select>
            {choice && (
              <small>
                {bot
                  ? `${botName(bots, choice)} will take this job.`
                  : `${botName(bots, choice)} will take it and can coordinate handoffs.`}
              </small>
            )}
          </section>
          {cadence !== "once" && (
            <section className="hb-time-fields">
              <label>
                Repeat
                <select
                  value={cadence}
                  onChange={(e) => setCadence(e.target.value)}
                >
                  <option value="daily">Daily</option>
                  <option value="weekdays">Every weekday</option>
                  <option value="weekly">Weekly · Monday</option>
                  {state.demo && <option value="quick">Every 30 seconds · test</option>}
                </select>
              </label>
              {cadence !== "quick" && (
                <div className="hb-time-pair">
                  <label>
                    At
                    <input
                      type="time"
                      value={time}
                      onChange={(e) => setTime(e.target.value)}
                    />
                  </label>
                  <label>
                    Timezone
                    <input
                      value={zone}
                      onChange={(e) => setZone(e.target.value)}
                    />
                  </label>
                </div>
              )}
            </section>
          )}
          <section className="hb-field">
            <label>
              Deliver as
              <select
                value={files.join(",")}
                onChange={(e) => setFiles(e.target.value ? e.target.value.split(",") : [])}
              >
                <option value="pdf,csv">Report with PDF and CSV</option>
                <option value="">Report in Inbox</option>
                <option value="pdf">Report with PDF</option>
                <option value="csv">Report with CSV</option>
                <option value="md">Report with Markdown</option>
              </select>
            </label>
            <small>Saved to your Inbox and artifact library.</small>
          </section>
          <details className="hb-form-options">
            <summary>Job title (optional)</summary>
            <label className="sr-only" htmlFor="hb-title">
              Title
            </label>
            <input id="hb-title" maxLength={180} value={title} onChange={(e) => setTitle(e.target.value)} />
          </details>
          {previewText && <p role="status">{previewText}</p>}
          {previewRequired && <p>Preview the first run of this draft to enable creation.</p>}
          {error && (
            <div role="alert" className="hb-notice">
              {error}
            </div>
          )}
          <div className="hb-actions">
            <SubmitButton
              className="hb-btn primary"
              busy={saving}
              disabled={previewing || !choice || previewRequired}
              pendingLabel="Saving…"
            >
              Create recurring schedule
            </SubmitButton>
            <Link className="hb-text-btn" to="/schedules">
              Cancel
            </Link>
            <button className="hb-btn " type="button" onClick={preview} disabled={busy || !choice} aria-busy={previewing}>
              Preview first run
            </button>
          </div>
          {state.demo && (
            <details className="hb-form-options">
              <summary>Sample jobs</summary>
              <div className="hb-actions">
                <Button
                  onClick={() => {
                    setBlueprint("");
                    setTitle("Morning workshop brief");
                    setOutcome("Summarise the sample support queue and give me the next steps.");
                  }}
                >
                  Use sample brief
                </Button>
                <Button
                  onClick={() => {
                    setBlueprint("");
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
        </form>
        <aside className="hb-form-aside">
          <h2>You stay in control</h2>
          <dl>
            <dt>First run</dt>
            <dd>
              {cadence === "once"
                ? "As soon as the hob is ready."
                : "Preview uses the timezone you choose."}
            </dd>
            <dt>Permission to act</dt>
            <dd>Hobs ask before accessing a restricted source or taking an action that needs approval.</dd>
            <dt>While you sleep</dt>
            <dd>Work continues during quiet hours. Finished work goes to your Inbox.</dd>
          </dl>
        </aside>
      </div>
    </div>
  );
}

export function Schedules() {
  const { state, team, bots, mutate, setMessage } = useDesk();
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
  const nextRun = scheduleList
    .filter((s) => !s.paused)
    .map((s) => s.next)
    .sort()[0];
  return (
    <div className="hb-page hb-schedules">
      <nav className="hb-breadcrumb" aria-label="Breadcrumb">
        <Link to="/hobs">
          <Icon name="back" size={16} /> Your Hobs
        </Link>
        <span>/</span>
        <span>Schedules</span>
      </nav>
      <h1>A rhythm for your Hobs.</h1>
      <p>Recurring jobs run on their schedule. The heartbeat checks for work that needs another look.</p>
      <div className="hb-schedule-toolbar">
        <p>{nextRun ? `Next run · ${date(nextRun)}` : "No upcoming runs"}</p>
        <Link className="hb-btn primary" to="/schedules/new">
          <Icon name="plus" size={15} /> New schedule
        </Link>
      </div>
      <section className="hb-table hb-schedule-table" aria-label="Recurring jobs">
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
                {botName(bots, a.bot)} · {(a.formats || []).map((f) => f.toUpperCase()).join(" / ") || "Inbox report"}
              </small>
            </div>
            <span className="hb-schedule-frequency">
              {a.cadence === "weekdays"
                ? "Weekdays"
                : a.cadence === "quick"
                  ? "Every 30 seconds"
                  : a.cadence === "weekly"
                    ? "Mondays"
                    : "Every day"}
              {a.cadence !== "quick" ? ` · ${a.time}` : ""}
            </span>
            <span>{a.paused ? "—" : date(a.next)}</span>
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
          </div>
        ))}
        {!scheduleList.length && <p className="hb-empty">No recurring jobs yet.</p>}
      </section>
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
  const [prefs, setPrefs] = useState<Prefs>(state.prefs);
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
    return [...new Set(["UTC", state.prefs.timezone, prefs.timezone].filter(zone => !zones.includes(zone))), ...zones];
  }, [state.prefs.timezone, prefs.timezone]);
  const deliveries = (state.deliveries || []).filter((d) => !d.archived && (!team || d.team === team.id)).slice(0, 2);
  return (
    <div className="hb-page hb-delivery-settings">
      <nav className="hb-breadcrumb" aria-label="Breadcrumb">
        <Link to="/inbox">
          <Icon name="back" size={16} /> Inbox
        </Link>
        <span>/</span>
        <span>Settings</span>
      </nav>
      <h1>Settings</h1>
      <p>Choose how Hob delivers reminders and what appears in chat.</p>
      <label className="hb-check hb-chat-preference">
        <input type="checkbox" checked={showDailyBrief} onChange={(e) => setShowDailyBrief(e.target.checked)} aria-describedby="brief-description" />
        <span>Show Today’s brief in chat<small id="brief-description">Start your chat with a daily round-up.</small></span>
      </label>
      <label className="hb-check hb-chat-preference">
        <input type="checkbox" checked={debug} onChange={(e) => setDebug(e.target.checked)} aria-describedby="activity-description" />
        <span>Show tool activity in chat<small id="activity-description">See the steps your helpers take as they work.</small></span>
      </label>
      <div className="hb-settings-spread">
        <div>
          <form className="hb-settings-form" action={save} onSubmit={beginSave}>
            <h2>Delivery and quiet hours</h2>
            <section className="hb-pref-line">
              <div>
                <strong>In-app Inbox</strong>
                <p>Every artifact and decision stays here.</p>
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
            <section className="hb-pref-line">
              <div>
                <strong id="quiet-hours-label">Quiet hours</strong>
                <p>Hold browser alerts and delivery sounds while work continues.</p>
              </div>
              <Switch aria-labelledby="quiet-hours-label" checked={quietHours} onChange={(on) => setPrefs((p) => ({ ...p, ...(on ? defaultQuietHours : { quietStart: "", quietEnd: "" }) }))} />
            </section>
            <div className="hb-form-aside hb-quiet-fields">
              <div className="hb-toolbar">
                {quietHours && <>
                  <label>
                    Quiet from
                    <input type="time" value={prefs.quietStart} onChange={(e) => change("quietStart", e.target.value)} />
                  </label>
                  <label>
                    Quiet until
                    <input type="time" value={prefs.quietEnd} onChange={(e) => change("quietEnd", e.target.value)} />
                  </label>
                </>}
                <label>
                  Timezone
                  {timezones ? <select required value={prefs.timezone} onChange={(e) => change("timezone", e.target.value)}>
                    {timezones.map((timezone) => <option key={timezone} value={timezone}>{timezone}</option>)}
                  </select> : <input required value={prefs.timezone} onChange={(e) => change("timezone", e.target.value)} />}
                </label>
              </div>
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
          <div className="hb-eyebrow">Inbox preview</div>
          <h2>A little work, done overnight.</h2>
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
