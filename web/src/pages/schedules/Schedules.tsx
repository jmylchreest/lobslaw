import { personName } from "../../lib/personName";
import { useMemo, useRef, useState } from "react";
import { Switch } from "../../components/ui";
import { CheckHistory, RunHistory } from "../../features/run-history";
import { WeekColumns, WeekList, type WeekColumn } from "../../features/week-ahead";
import { useDesk } from "../../frame/DeskProvider";
import { HobPortrait } from "../../features/hob-portrait";
import { date, type Monitor } from "../../lib/model";
import { botName } from "../../lib/presentation";
import { asPressed, cadenceShort, clockTime, isFinished, nextRunOnly, routineFrequency, scheduleSuggestions, scheduleZone, weekAhead } from "../../lib/schedule";
import { cadenceText } from "../../lib/scheduleReceiptTime";
import { RoutineScheduleEditor } from "../../features/routine-schedule-editor";
import { browserTimeZone } from "../../lib/timezone";
import { usePhoneLayout } from "../../frame/WorkspaceHeader";
import { useRoutineHistories } from "../../lib/useRoutineHistories";
import { PanelPage } from "../../templates/panel-page";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Callout } from "../../ui/callout";
import { Columns } from "../../ui/columns";
import { KeepFocus } from "../../ui/keep-focus";
import { Notice } from "../../ui/notice";
import { Row, RowActions, RowList } from "../../ui/row-list";
import { Section } from "../../ui/section";

const capital = (words: string) => words.charAt(0).toUpperCase() + words.slice(1);

const nothingDue = { read: "No upcoming runs", loading: "Checking for upcoming runs…", failed: "No upcoming runs could be read" };
const dueLater = { read: "Nothing in the next seven days. Next run", loading: "Checking for upcoming runs… Next known run", failed: "Next known run" };

export function Schedules() {
  const { state, team, bots, mutate, setMessage, reload, user, userName } = useDesk();
  const phone = usePhoneLayout();
  const zone = scheduleZone(state.prefs.timezone);
  const { histories, history, refresh } = useRoutineHistories();
  const [editingRoutine, setEditingRoutine] = useState<{ bot: string; id: string }>();

  // One write at a time for each row; other rows carry on.
  const sending = useRef(new Map<string, string>());
  const [busy, setBusy] = useState<ReadonlyMap<string, string>>(new Map());
  async function send(key: string, action: string, path: string, body: unknown, done: string) {
    if (sending.current.has(key)) return;
    sending.current.set(key, action);
    setBusy(new Map(sending.current));
    try {
      await mutate(path, body);
      setMessage(done);
    } catch (error) {
      setMessage((error as Error).message);
    } finally {
      sending.current.delete(key);
      setBusy(new Map(sending.current));
    }
  }

  // The server lists these in no fixed order.
  const schedules = asPressed("schedules", state.schedules || [], busy).filter(a => !team || a.team === team.id)
    .sort((a, b) => clockTime(a.time).localeCompare(clockTime(b.time)) || a.title.localeCompare(b.title));
  const monitors = asPressed("monitors", state.monitors || [], busy).filter(a => !team || a.team === team.id).sort((a, b) => a.name.localeCompare(b.name));
  const botRoutines = histories.filter(row => (row.source === "bot" || row.source === "commitment") && (!team || !row.team || row.team === team.id)).sort((a, b) => a.title.localeCompare(b.title));
  const hearthHistories = new Map(histories.filter(row => row.source === "hearth").map(row => [row.id, row]));
  // Runs can outlive their jobs, so link only kept ones.
  const keptJobs = new Set((state.jobs || []).map(j => j.id));
  const paused = state.prefs.checksPaused;

  const entries = new Map([
    ...schedules.map(a => [a.id, { title: a.title, bot: a.bot, often: cadenceShort(a) }] as const),
    ...botRoutines.map(row => [`bot:${row.id}`, { title: row.title, bot: row.bot, often: row.source === "commitment" ? "Once" : "Bot routine" }] as const),
  ]);
  // Runs are to the minute, so the week changes no faster.
  const now = Math.floor(Date.now() / 60_000) * 60_000;
  const timings = JSON.stringify([
    schedules.map(({ id, cadence, time, date, days, timezone, next, paused, completed }) => ({ id, cadence, time, date, days, timezone, next, paused, completed })),
    botRoutines.flatMap(row => !row.paused && row.nextRun ? [{ id: `bot:${row.id}`, next: row.nextRun }] : []),
  ]);
  const week = useMemo(() => {
    const [routines, others] = JSON.parse(timings) as [Parameters<typeof weekAhead>[0], Parameters<typeof weekAhead>[3]];
    return weekAhead(routines, zone, now, others);
  }, [timings, zone, now]);
  const days: WeekColumn[] = week.map(day => ({ date: day.date, entries: day.runs.flatMap(run => {
    const entry = entries.get(run.id);
    return entry ? [{ key: `${run.id}@${run.at}`, time: run.time, paused: run.paused, ...entry }] : [];
  }) }));
  const nextRun = schedules.filter(a => !a.paused && !isFinished(a)).map(a => a.next)
    .concat(botRoutines.filter(row => !row.paused && row.nextRun).map(row => row.nextRun!)).sort()[0];
  const due = (at: string) => Date.parse(at) <= Date.now();
  const nextOnly = [
    botRoutines.some(row => row.source === "bot" && !row.paused) && "bot routines",
    schedules.some(a => !a.paused && !isFinished(a) && nextRunOnly(a)) && "schedules in zones this browser can’t read",
  ].filter(Boolean).join(" and ");
  const weekNote = [
    history === "failed" && "Bot routines could not be read, so some runs may be missing.",
    nextOnly && `${capital(nextOnly)} show their next run only.`,
    zone !== browserTimeZone() && `Times are in ${zone}.`,
  ].filter(Boolean).join(" ");
  const nextCheck = monitors.filter(m => !m.paused).map(m => m.next).sort()[0];
  const quiet = !!state.prefs.quietStart && !!state.prefs.quietEnd && state.prefs.quietStart !== state.prefs.quietEnd;

  const acts = (section: string, id: string, action: string) =>
    send(`${section}/${id}`, action, `${section}/${encodeURIComponent(id)}`, { action }, action === "run" ? "Run queued" : action === "check" ? "Check complete" : "Saved");

  const pauseButton = useRef<HTMLButtonElement>(null);
  const resumeButton = useRef<HTMLButtonElement>(null);
  const setChecksPaused = (value: boolean) => send("heartbeat", "pause", "heartbeat", { paused: value }, "Saved");
  const every = (minutes: number) => minutes === 1 ? "every minute" : `every ${minutes} minutes`;
  function remove(monitor: Monitor) {
    if (window.confirm("Remove this watch and its stored credential?")) void acts("monitors", monitor.id, "delete");
  }

  const watch = <ButtonLink to="/schedules/monitor">Watch something</ButtonLink>;
  const add = <ButtonLink to="/jobs/new?cadence=daily" icon="plus" iconOnly={phone} tone="primary">New schedule</ButtonLink>;
  return <PanelPage title={phone ? "Schedules" : "The week ahead"}
    actions={phone ? add : <RowActions>{watch}{add}</RowActions>}
    banner={paused && <KeepFocus fallback={pauseButton}>
      <Notice standing title="Watches are paused." action={<Button ref={resumeButton} busy={busy.has("heartbeat")} onClick={() => setChecksPaused(false)}>Start watching again</Button>}>
        Schedules still run on time.
      </Notice>
    </KeepFocus>}
    note="Pausing a schedule stops future runs. A job already running keeps going until you stop it. Jobs and watches carry on through quiet hours.">
    {!!entries.size && (phone ? <WeekList days={days} partial={!!nextOnly || history !== "read"} /> : <WeekColumns days={days} />)}
    {days.every(day => !day.entries.length) && <p>{!nextRun ? nothingDue[history] : due(nextRun) ? "A run is due now." : `${dueLater[history]} · ${date(nextRun, zone)}`}</p>}
    {weekNote && <p>{weekNote}</p>}
    {editingRoutine && <RoutineScheduleEditor botId={editingRoutine.bot} id={editingRoutine.id} onClose={() => setEditingRoutine(undefined)} onSaved={() => {
      setEditingRoutine(undefined);
      refresh();
      void reload();
      // Another server may take a moment to see the change, so read again shortly.
      setTimeout(() => { refresh(); void reload(); }, 1500);
    }} />}
    <Columns>
      <Section title={schedules.length ? "On repeat" : "Start with an example"}>
        <KeepFocus>{schedules.length ? <RowList>
          {schedules.map(a => {
            const history = hearthHistories.get(a.id);
            const done = isFinished(a);
            const waiting = busy.has(`schedules/${a.id}`);
            const detail = [...new Set([done ? "Finished" : a.paused && "Paused", routineFrequency(a, zone), a.status !== "Queued" && a.status])].filter(Boolean).join(" · ");
            return <Row key={a.id} lead={<HobPortrait bot={a.bot} size={38} />} title={a.title} detail={detail}
              end={!done && <Switch aria-label={a.title} aria-disabled={waiting || undefined} checked={!a.paused} onChange={on => acts("schedules", a.id, on ? "resume" : "pause")} />}>
              <p>{botName(bots, a.bot)} · Hearth schedule{history?.owner && ` · ${personName(history.owner, user, userName, bots)}`} · {(a.formats || []).map(f => f.toUpperCase()).join(" / ") || "Note in Files"}</p>
              {!a.paused && !done && <p>{due(a.next) ? "Due now" : `Next run ${date(a.next, zone)}`}</p>}
              <RowActions>
                <ButtonLink to={`/jobs/new?edit=${encodeURIComponent(a.id)}`}>Edit schedule</ButtonLink>
                <Button busy={waiting} onClick={() => acts("schedules", a.id, "run")}>Run now</Button>
                {a.last && <ButtonLink to={`/jobs/${encodeURIComponent(a.last)}`}>Last job</ButtonLink>}
              </RowActions>
              {/* The server lists runs newest first, so this stays as it comes. */}
              <RunHistory history={history?.history ?? a.history} keptJobs={keptJobs} zone={zone} />
            </Row>;
          })}
        </RowList> : <RowList>
          {scheduleSuggestions.map(s => <Row key={s.title} title={s.title} detail={s.outcome}
            end={<ButtonLink to={`/jobs/new?example=${encodeURIComponent(s.title)}`} label={`Use ${s.title}`}>Use this</ButtonLink>} />)}
        </RowList>}</KeepFocus>
        {history === "failed" && <p role="status">Routine history is unavailable. Try again shortly.</p>}
        <KeepFocus>{!!botRoutines.length && <Section title="Bot routines and reminders">
          <RowList>
            {botRoutines.map(row => <Row key={row.id} lead={<HobPortrait bot={row.bot} size={38} />} title={row.title}
              detail={[row.source === "commitment" ? ["Once", row.history[0]?.outcome && capital(row.history[0].outcome)].filter(Boolean).join(" · ") : row.paused && "Paused", row.source !== "commitment" && `${cadenceText(row.schedule)}${!/^(CRON_TZ|TZ)=/.test(row.schedule) && row.timezone !== "unknown" && row.timezone ? ` (${row.timezone})` : ""}`].filter(Boolean).join(" · ")}>
              <p>{botName(bots, row.bot)} · {personName(row.owner, user, userName, bots)}</p>
              {!row.paused && row.nextRun && <p>{due(row.nextRun) ? "Due now" : `Next run ${date(row.nextRun, zone)}`}</p>}
              <RowActions><Button onClick={() => setEditingRoutine({ bot: row.bot, id: row.id })}>Edit or delete</Button><ButtonLink to={`/bots/${encodeURIComponent(row.bot)}`}>Open hob</ButtonLink></RowActions>
              <RunHistory history={row.history} keptJobs={keptJobs} zone={zone} />
            </Row>)}
          </RowList>
        </Section>}</KeepFocus>
      </Section>
      <Section title="Keeping watch">
        <KeepFocus>{monitors.length ? <RowList>
          {monitors.map(a => {
            const waiting = busy.has(`monitors/${a.id}`);
            return <Row key={a.id} lead={<HobPortrait bot={a.bot} size={38} />} title={a.name}
              detail={[a.paused && "Paused", capital(every(a.interval)), a.status || "Waiting for the first check"].filter(Boolean).join(" · ")}
              end={<Switch aria-label={a.name} aria-disabled={waiting || undefined} checked={!a.paused} onChange={on => acts("monitors", a.id, on ? "resume" : "pause")} />}>
              <p>{botName(bots, a.bot)} · Last {date(a.last, zone)} · Next {date(a.next, zone)}</p>
              <RowActions>
                <Button busy={waiting} onClick={() => acts("monitors", a.id, "check")}>Check now</Button>
                <Button busy={waiting} onClick={() => remove(a)}>Remove</Button>
              </RowActions>
              <details>
                <summary>Saved procedure</summary>
                <p>{a.protocol === "form" ? `Run ${a.readAction} on` : "GET"} {a.url}; observe <code>{a.field}</code>
                  {a.match ? ` for “${a.match}”` : " for changes"} {every(a.interval)}.</p>
                {a.fixUrl && <p>When matched, POST to {a.fixUrl} and verify the field again.</p>}
                {a.investigation && <p>On a match: {a.investigation}</p>}
              </details>
              <CheckHistory history={a.history} zone={zone} />
            </Row>;
          })}
        </RowList> : <p>Nothing being watched yet.</p>}</KeepFocus>
        <p>Last heartbeat · {date(state.last, zone)}<br />
          {paused ? "Automatic source checks paused." : nextCheck ? `Next source check · ${date(nextCheck, zone)}` : "No sources to check yet"}</p>
        <KeepFocus fallback={resumeButton}><RowActions>
          {phone && watch}
          {!paused && <Button ref={pauseButton} busy={busy.has("heartbeat")} onClick={() => setChecksPaused(true)}>Pause all watches</Button>}
        </RowActions></KeepFocus>
        <Callout title={quiet ? `Quiet from ${state.prefs.quietStart} to ${state.prefs.quietEnd}` : "No quiet hours"}
          action={<ButtonLink to="/settings/delivery" label="Change quiet hours">Change</ButtonLink>}>
          {quiet ? "Browser alerts wait. Finished work still arrives." : "Browser alerts can arrive at any time."}
        </Callout>
        {state.demo && <Section title="Test source">
          <p>Change the sample status, then use Check now on a watch.</p>
          <RowActions>
            <Button busy={busy.has("sample")} onClick={() => send("sample", "set", "sample", { value: "failure" }, "Sample source now reports failure.")}>Simulate a failure</Button>
            <Button busy={busy.has("sample")} onClick={() => send("sample", "set", "sample", { value: "healthy" }, "Sample source is healthy.")}>Reset sample state</Button>
          </RowActions>
        </Section>}
      </Section>
    </Columns>
  </PanelPage>;
}
