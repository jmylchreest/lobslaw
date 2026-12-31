import { Link, useSearchParams } from "react-router-dom";
import { useChatAsks } from "../../components/ChatSessions";
import { JobSection } from "../../features/job-row";
import { useDesk } from "../../frame/DeskProvider";
import { BOARD_COLUMNS, BOARD_TIMES, DEFAULT_BOARD_TIME, inBoardTime, type BoardColumn } from "../../hearth/boardCards";
import { botName } from "../../hearth/presentation";
import { serverNow } from "../../hearth/progress";
import { scheduleZone } from "../../hearth/schedule";
import { useRoutineHistories } from "../../hearth/useRoutineHistories";
import { usePhoneLayout } from "../../hearth/WorkspaceHeader";
import { homeRequests } from "../../lib/homeRequests";
import { jobList, runList } from "../../lib/jobRows";
import { known, unreadUntil } from "../../lib/standing";
import { PanelPage } from "../../templates/panel-page";
import { Button } from "../../ui/button";
import { Columns } from "../../ui/columns";
import { KeepFocus } from "../../ui/keep-focus";
import { Pills } from "../../ui/pills";
import { SelectPill } from "../../ui/select-pill";
import { Toolbar } from "../../ui/toolbar";

const SHORT = { needs: "Waiting", progress: "Running", done: "Finished" };
const NONE_FINISHED = { today: "today", week: "this week" };

export function Jobs() {
  const { state, team, bots, threads, taskRecords, work, inbox, read, newJob } = useDesk();
  const sessions = useChatAsks();
  const routines = useRoutineHistories();
  const [params, setParams] = useSearchParams();
  const phone = usePhoneLayout();
  const now = serverNow(state);
  const zone = scheduleZone(state.prefs.timezone);
  const enabled = bots.filter(bot => bot.enabled);
  // Filters live in the address, so Back from a job keeps them.
  const time = BOARD_TIMES.find(option => option.id === params.get("time"))?.id ?? DEFAULT_BOARD_TIME;
  // The asked-for hob holds until the list says otherwise.
  const asked = params.get("hob") ?? "", listed = enabled.some(bot => bot.id === asked);
  const hob = listed || !read.hobs ? asked : "";
  // Only phones offer one section at a time.
  const show: BoardColumn | "all" = (phone && BOARD_COLUMNS.find(column => column === params.get("show"))) || "all";

  function changed(name: string, value: string, usual: string, previous = params) {
    const next = new URLSearchParams(previous);
    if (value === usual) next.delete(name);
    else next.set(name, value);
    return next;
  }
  const choose = (name: string, value: string, usual: string) => setParams(previous => changed(name, value, usual, previous), { replace: true });
  const widen = (name: string, value: string, usual: string, label: string) => <Link to={{ search: `${changed(name, value, usual)}` }} replace>{label}</Link>;

  const reasons = Object.fromEntries(bots.map(bot => [bot.id, sessions[bot.id]?.ask?.reason]));
  const lists = jobList({ threads, requests: homeRequests(inbox, taskRecords, reasons, state.demo), bots, state, approvals: taskRecords, time, hob, now, zone });
  const runs = runList({ state, routines: routines.histories, team: team?.id, bots, hob, now, zone });

  const name = hob && botName(bots, hob);
  const others = (count: number, what: string) => count > 0 && <p>Other hobs have {count} {what}. {widen("hob", "", "", "Show all hobs")}</p>;
  const { older } = lists.hidden;
  const noneFinished = !older || time === "all" ? name ? `${name} has no finished jobs${time === "all" ? "" : ` ${NONE_FINISHED[time]}`}.` : "Finished jobs land here."
    : `${name ? `${name} finished nothing` : "Nothing finished"} ${NONE_FINISHED[time]}.`;
  const nothingScheduled = routines.history === "failed" ? `${name ? `No known schedule is due for ${name}` : "No schedules are due"}, but bot routines could not be read.`
    : routines.history === "loading" ? "Checking bot routines." : name ? `Nothing is scheduled for ${name}.` : "Nothing is scheduled.";

  const { needsKnown, runningKnown, checking, notes } = known(state, read);
  const unread = unreadUntil(work);
  const finishedKnown = needsKnown && !!read.activity && (!unread || !inBoardTime({ ended: unread }, time, now, zone));
  // An empty list is only "0" once it has been read.
  const counted = (read: boolean, rows: readonly unknown[]) => read || rows.length ? rows.length : undefined;
  const unsure = (what: string) => checking ? `Checking ${what}.` : `Couldn’t check ${what}.`;
  const more = (read: boolean, rows: readonly unknown[]) => !read && !checking && rows.length > 0 && <p>There may be more.</p>;

  const section = (column: BoardColumn) => {
    if (show !== "all" && show !== column) return;
    if (column === "needs") return <JobSection title="Waiting for you" count={counted(needsKnown, lists.waiting)} rows={lists.waiting}
      empty={!needsKnown ? unsure("what is waiting on you") : name ? `Nothing from ${name} is waiting on you.` : "Nothing is waiting on you."} foot={<>{more(needsKnown, lists.waiting)}{others(lists.hidden.waiting, "waiting")}</>} />;
    if (column === "progress") return <JobSection title="Running" count={counted(runningKnown, lists.running)} rows={lists.running}
      empty={!runningKnown ? unsure("everything that is running") : name ? `${name} has no jobs running.` : "No jobs running. Start one with New job."} foot={<>{more(runningKnown, lists.running)}{others(lists.hidden.running, "running")}</>} />;
    return <JobSection title="Finished" count={counted(finishedKnown, lists.finished)} rows={lists.finished}
      empty={finishedKnown ? noneFinished : unsure("everything that has finished")}
      foot={<>{more(finishedKnown, lists.finished)}{older > 0 && <p>{older} older finished {older === 1 ? "job is" : "jobs are"} hidden. {widen("time", "all", DEFAULT_BOARD_TIME, "Show all time")}</p>}</>} />;
  };

  const filters = <>
    <SelectPill label="Time" value={time} options={BOARD_TIMES.map(({ id, label }) => ({ value: id, label }))} onChange={value => choose("time", value, DEFAULT_BOARD_TIME)} />
    <SelectPill label="Hob" value={hob} options={[{ value: "", label: "All hobs" }, ...(hob && !listed ? [{ value: hob, label: name }] : []), ...enabled.map(bot => ({ value: bot.id, label: botName(bots, bot.id) }))]} onChange={value => choose("hob", value, "")} />
  </>;
  const add = <Button tone="primary" icon="plus" iconOnly={phone} onClick={() => newJob()}>New job</Button>;
  // Phone counts cover every hob, so a filter hides nothing from them.
  const counts = { needs: lists.waiting.length + lists.hidden.waiting, progress: lists.running.length + lists.hidden.running, done: undefined };

  return <PanelPage title="Jobs" note={notes.join(" ") || undefined} actions={phone ? add : <Toolbar>{filters}{add}</Toolbar>}>
    {phone && <Pills label="Show" value={show} onChange={value => choose("show", value, "all")}
      options={[{ value: "all", label: "All" }, ...BOARD_COLUMNS.map(id => ({ value: id, label: SHORT[id], count: counts[id] }))]} />}
    {phone && <Toolbar>{filters}</Toolbar>}
    <KeepFocus>
      <Columns>
        {show !== "done" && <div>{section("needs")}{section("progress")}</div>}
        {(show === "all" || show === "done") && <div>
          {section("done")}
          {show === "all" && <JobSection title="Coming up" rows={runs.rows} empty={nothingScheduled} foot={<>
            {others(runs.hidden, "scheduled")}
            {routines.history !== "read" && runs.rows.length > 0 && <p>{routines.history === "failed" ? "Bot routines could not be read." : "Checking bot routines."}</p>}
            <p><Link to="/schedules">All schedules</Link></p>
          </>} />}
        </div>}
      </Columns>
    </KeepFocus>
  </PanelPage>;
}
