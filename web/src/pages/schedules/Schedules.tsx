import { useEffect, useRef, useState } from "react";
import { request } from "../../api";
import { pollSerially, Switch, useAsyncAction } from "../../components/ui";
import { RunHistory } from "../../features/run-history";
import { WeekColumns, WeekList, type WeekColumn } from "../../features/week-ahead";
import { useDesk } from "../../frame/DeskProvider";
import { HobPortrait } from "../../hearth/HobPortrait";
import { date, type Monitor, type RoutineHistory } from "../../hearth/model";
import { botName } from "../../hearth/presentation";
import { cadenceShort, routineFrequency, scheduleSuggestions, scheduleZone, weekAhead } from "../../hearth/schedule";
import { receiptCadence } from "../../hearth/scheduleReceiptTime";
import { usePhoneLayout } from "../../hearth/WorkspaceHeader";
import { moveFocus } from "../../lib/focus";
import { PanelPage } from "../../templates/panel-page";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Callout } from "../../ui/callout";
import { Columns } from "../../ui/columns";
import { NoticeBar } from "../../ui/notice-bar";
import { Row, RowActions, RowList } from "../../ui/row-list";
import { Section } from "../../ui/section";

const routineHistoryPollMs = 30_000;

export function Schedules() {
  const { state, team, bots, mutate, setMessage } = useDesk();
  const phone = usePhoneLayout();
  const zone = scheduleZone(state.prefs.timezone);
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

  // The server lists these in no fixed order.
  const schedules = (state.schedules || []).filter(a => !team || a.team === team.id).sort((a, b) => a.time.localeCompare(b.time) || a.title.localeCompare(b.title));
  const monitors = (state.monitors || []).filter(a => !team || a.team === team.id).sort((a, b) => a.name.localeCompare(b.name));
  const botRoutines = histories.filter(row => row.source === "bot" && (!team || !row.team || row.team === team.id)).sort((a, b) => a.title.localeCompare(b.title));
  const hearthHistories = new Map(histories.filter(row => row.source === "hearth").map(row => [row.id, row]));
  // Older runs can outlive their jobs, which the workspace prunes; only link to jobs still kept.
  const keptJobs = new Set((state.jobs || []).map(j => j.id));
  const paused = state.prefs.checksPaused;

  const entries = new Map([
    ...schedules.map(a => [a.id, { title: a.title, bot: a.bot, often: cadenceShort(a) }] as const),
    ...botRoutines.map(row => [`bot:${row.id}`, { title: row.title, bot: row.bot, often: "Bot routine" }] as const),
  ]);
  const days: WeekColumn[] = weekAhead(schedules, zone, Date.now(),
    botRoutines.flatMap(row => !row.paused && row.nextRun ? [{ id: `bot:${row.id}`, next: row.nextRun }] : []))
    .map(day => ({ date: day.date, entries: day.runs.map(run => ({ key: `${run.id}@${run.at}`, time: run.time, paused: run.paused, ...entries.get(run.id)! })) }));
  const nextRun = schedules.filter(a => !a.paused && !a.completed).map(a => a.next)
    .concat(botRoutines.filter(row => !row.paused && row.nextRun).map(row => row.nextRun!)).sort()[0];
  const nextCheck = monitors.filter(m => !m.paused).map(m => m.next).sort()[0];
  const quiet = !!state.prefs.quietStart && !!state.prefs.quietEnd && state.prefs.quietStart !== state.prefs.quietEnd;

  const { run } = useAsyncAction();
  function send(path: string, body: unknown, done: string, after?: () => void) {
    run(async () => {
      try {
        await mutate(path, body);
        setMessage(done);
        after?.();
      } catch (error) {
        setMessage((error as Error).message);
      }
    });
  }
  const acts = (section: string, id: string, action: string, after?: () => void) =>
    send(`${section}/${encodeURIComponent(id)}`, { action }, action === "run" ? "Run queued" : action === "check" ? "Check complete" : "Saved", after);

  const pauseButton = useRef<HTMLButtonElement>(null);
  const resumeButton = useRef<HTMLButtonElement>(null);
  const watching = useRef<HTMLDivElement>(null);
  // The pressed button goes, so focus moves to its opposite once drawn.
  function setChecksPaused(value: boolean) {
    const from = document.activeElement;
    send("heartbeat", { paused: value }, "Saved", () => requestAnimationFrame(() => moveFocus(from, (value ? resumeButton : pauseButton).current)));
  }
  function remove(monitor: Monitor) {
    if (!window.confirm("Remove this monitor and its stored credential?")) return;
    const from = document.activeElement;
    acts("monitors", monitor.id, "delete", () => requestAnimationFrame(() => moveFocus(from, watching.current)));
  }

  const watch = <ButtonLink to="/schedules/monitor">Watch something</ButtonLink>;
  const add = <ButtonLink to="/jobs/new?cadence=daily" icon="plus" iconOnly={phone} tone="primary">New schedule</ButtonLink>;
  return <PanelPage title={phone ? "Schedules" : "The week ahead"}
    actions={phone ? add : <RowActions>{watch}{add}</RowActions>}
    banner={paused && <NoticeBar title="Watches are paused." action={<Button ref={resumeButton} onClick={() => setChecksPaused(false)}>Start watching again</Button>}>
      Schedules still run on time.
    </NoticeBar>}
    note="Pausing a schedule stops future runs. A job already running keeps going until you stop it. Jobs and watches carry on through quiet hours.">
    {!!entries.size && (phone ? <WeekList days={days} /> : <WeekColumns days={days} />)}
    {days.every(day => !day.entries.length) && <p>{nextRun ? `Nothing in the next seven days. Next run · ${date(nextRun)}` : "No upcoming runs"}</p>}
    <Columns>
      <Section title={schedules.length ? "On repeat" : "Start with an example"}>
        {schedules.length ? <RowList>
          {schedules.map(a => {
            const history = hearthHistories.get(a.id);
            const done = !!a.completed && !a.completed.startsWith("0001");
            const detail = [done ? "Finished" : a.paused && "Paused", routineFrequency(a, zone), a.status !== "Queued" && a.status].filter(Boolean).join(" · ");
            return <Row key={a.id} lead={<HobPortrait bot={a.bot} size={38} />} title={a.title} detail={detail}
              end={!done && <Switch aria-label={a.title} checked={!a.paused} onChange={on => acts("schedules", a.id, on ? "resume" : "pause")} />}>
              <p>{botName(bots, a.bot)} · Hearth schedule{history?.owner && ` · ${history.owner}`} · {(a.formats || []).map(f => f.toUpperCase()).join(" / ") || "Inbox report"}</p>
              {!a.paused && !done && <p>Next run {date(a.next)}</p>}
              <RowActions>
                <Button onClick={() => acts("schedules", a.id, "run")}>Run now</Button>
                {a.last && <ButtonLink to={`/jobs/${encodeURIComponent(a.last)}`}>Last job</ButtonLink>}
              </RowActions>
              {/* The server lists runs newest first, so this stays as it comes. */}
              <RunHistory history={history?.history ?? a.history} keptJobs={keptJobs} />
            </Row>;
          })}
        </RowList> : <RowList>
          {scheduleSuggestions.map(s => <Row key={s.title} title={s.title} detail={s.outcome}
            end={<ButtonLink to={`/jobs/new?example=${encodeURIComponent(s.title)}`} label={`Use ${s.title}`}>Use this</ButtonLink>} />)}
        </RowList>}
        {historyError && <p role="status">Routine history is unavailable. Try again shortly.</p>}
        {!!botRoutines.length && <Section title="Bot routines">
          <RowList>
            {botRoutines.map(row => <Row key={row.id} lead={<HobPortrait bot={row.bot} size={38} />} title={row.title}
              detail={[row.paused && "Paused", receiptCadence(row.schedule).label, row.timezone].filter(Boolean).join(" · ")}>
              <p>{botName(bots, row.bot)} · {row.owner}</p>
              {!row.paused && row.nextRun && <p>Next run {date(row.nextRun)}</p>}
              <RowActions><ButtonLink to={`/bots/${encodeURIComponent(row.bot)}`}>Open hob</ButtonLink></RowActions>
              <RunHistory history={row.history} keptJobs={keptJobs} />
            </Row>)}
          </RowList>
        </Section>}
      </Section>
      <Section title="Keeping watch">
        <div ref={watching} tabIndex={-1}>
          {monitors.length ? <RowList>
            {monitors.map(a => <Row key={a.id} lead={<HobPortrait bot={a.bot} size={38} />} title={a.name}
              detail={[a.paused && "Paused", `Every ${a.interval} minutes`, a.status || "Waiting for the first check"].filter(Boolean).join(" · ")}
              end={<Switch aria-label={a.name} checked={!a.paused} onChange={on => acts("monitors", a.id, on ? "resume" : "pause")} />}>
              <p>{botName(bots, a.bot)} · Last {date(a.last)} · Next {date(a.next)}</p>
              <RowActions>
                <Button onClick={() => acts("monitors", a.id, "check")}>Check now</Button>
                <Button onClick={() => remove(a)}>Remove</Button>
              </RowActions>
              <details>
                <summary>Saved procedure</summary>
                <p>{a.protocol === "form" ? `Run ${a.readAction} on` : "GET"} {a.url}; observe <code>{a.field}</code>
                  {a.match ? ` for “${a.match}”` : " for changes"} every {a.interval} min.</p>
                {a.fixUrl && <p>When matched, POST to {a.fixUrl} and verify the field again.</p>}
                {a.investigation && <p>On a match: {a.investigation}</p>}
              </details>
              {!!a.history?.length && <details>
                <summary>Check history</summary>
                <ul>{[...a.history].reverse().map(h => <li key={h.at}>{date(h.at)} · {h.status}</li>)}</ul>
              </details>}
            </Row>)}
          </RowList> : <p>Nothing being watched yet.</p>}
        </div>
        <p>Last heartbeat · {date(state.last)}<br />
          {paused ? "Automatic source checks paused." : nextCheck ? `Next source check · ${date(nextCheck)}` : "No sources to check yet"}</p>
        <RowActions>
          {phone && watch}
          {!paused && <Button ref={pauseButton} onClick={() => setChecksPaused(true)}>Pause all watches</Button>}
        </RowActions>
        <Callout title={quiet ? `Quiet from ${state.prefs.quietStart} to ${state.prefs.quietEnd}` : "No quiet hours"}
          action={<ButtonLink to="/settings/delivery" label="Change quiet hours">Change</ButtonLink>}>
          {quiet ? "Browser alerts wait. Finished work still arrives." : "Browser alerts can arrive at any time."}
        </Callout>
        {state.demo && <Section title="Test source">
          <p>Change the sample status, then use Check now on a saved monitor.</p>
          <RowActions>
            <Button onClick={() => send("sample", { value: "failure" }, "Sample source now reports failure.")}>Simulate a failure</Button>
            <Button onClick={() => send("sample", { value: "healthy" }, "Sample source is healthy.")}>Reset sample state</Button>
          </RowActions>
        </Section>}
      </Section>
    </Columns>
  </PanelPage>;
}
