import { Link, useSearchParams } from "react-router-dom";
import { JobSection } from "../../features/job-row";
import { useDesk } from "../../frame/DeskProvider";
import { BOARD_COLUMNS, BOARD_TIMES, DEFAULT_BOARD_TIME, boardColumns, type BoardColumn } from "../../hearth/boardCards";
import { botName } from "../../hearth/presentation";
import { serverNow } from "../../hearth/progress";
import { cadenceShort, scheduleZone } from "../../hearth/schedule";
import { usePhoneLayout } from "../../hearth/WorkspaceHeader";
import { jobRow, type JobRow } from "../../lib/jobRows";
import { comingUp, runTime } from "../../lib/today";
import { PanelPage } from "../../templates/panel-page";
import { Button } from "../../ui/button";
import { Columns } from "../../ui/columns";
import { KeepFocus } from "../../ui/keep-focus";
import { Pills } from "../../ui/pills";
import { RowActions } from "../../ui/row-list";
import { SelectPill } from "../../ui/select-pill";

const RUNS_SHOWN = 4;
const SHORT = { needs: "Waiting", progress: "Running", done: "Finished" };

export function Jobs() {
  const { state, team, bots, threads, taskRecords, newJob } = useDesk();
  const [params, setParams] = useSearchParams();
  const phone = usePhoneLayout();
  const now = serverNow(state);
  const zone = scheduleZone(state.prefs.timezone);
  const enabled = bots.filter(bot => bot.enabled);
  // Filters live in the address, so Back from a job keeps them.
  const time = BOARD_TIMES.find(option => option.id === params.get("time"))?.id ?? DEFAULT_BOARD_TIME;
  const hob = enabled.find(bot => bot.id === params.get("hob"))?.id ?? "";
  // Only phones offer one section at a time.
  const show: BoardColumn | "all" = (phone && BOARD_COLUMNS.find(column => column.id === params.get("show"))?.id) || "all";

  function choose(name: string, value: string, usual: string) {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      if (value === usual) next.delete(name);
      else next.set(name, value);
      return next;
    }, { replace: true });
  }

  const cards = boardColumns(threads, { time, hob, progress: state.progress, now });
  const [waiting, running, finished] = BOARD_COLUMNS.map(({ id, title, empty }) => {
    const rows = cards[id].map(card => jobRow(card, { name: botName(bots, card.hob), state, approvals: taskRecords, now }));
    return (show === "all" || show === id) && <JobSection title={title} count={rows.length} rows={rows} empty={empty} />;
  });
  const runs: JobRow[] = comingUp(state, team?.id).filter(run => !hob || run.bot === hob).slice(0, RUNS_SHOWN)
    .map(run => ({ key: run.id, bot: run.bot, hob: botName(bots, run.bot), title: run.title, to: "/schedules", detail: cadenceShort(run), end: runTime(run.next, now, zone) }));

  const filters = <>
    <SelectPill label="Time" value={time} options={BOARD_TIMES.map(({ id, label }) => ({ value: id, label }))} onChange={value => choose("time", value, DEFAULT_BOARD_TIME)} />
    <SelectPill label="Hob" value={hob} options={[{ value: "", label: "All hobs" }, ...enabled.map(bot => ({ value: bot.id, label: botName(bots, bot.id) }))]} onChange={value => choose("hob", value, "")} />
  </>;
  const add = <Button tone="primary" icon="plus" iconOnly={phone} onClick={() => newJob()}>New job</Button>;

  return <PanelPage title="Jobs" actions={phone ? add : <RowActions>{filters}{add}</RowActions>}>
    {phone && <Pills label="Show" value={show} onChange={value => choose("show", value, "all")}
      options={[{ value: "all", label: "All" }, ...BOARD_COLUMNS.map(({ id }) => ({ value: id, label: SHORT[id], count: id === "done" ? undefined : cards[id].length }))]} />}
    {phone && <RowActions>{filters}</RowActions>}
    <KeepFocus>
      <Columns>
        {show !== "done" && <div>{waiting}{running}</div>}
        {(show === "all" || show === "done") && <div>
          {finished}
          {show === "all" && <JobSection title="Coming up" rows={runs} empty="Nothing is scheduled." foot={<p><Link to="/schedules">All schedules</Link></p>} />}
        </div>}
      </Columns>
    </KeepFocus>
  </PanelPage>;
}
