import { useSearchParams } from "react-router-dom";
import { RequestList } from "../../features/request-list";
import { useDesk } from "../../frame/DeskProvider";
import { emptyTitle, requestFilters, requestPage, taskCategory, type RequestFilter } from "../../lib/requestList";
import { PanelPage } from "../../templates/panel-page";
import { Button } from "../../ui/button";
import { Notice } from "../../ui/notice";
import { Pills } from "../../ui/pills";

export function Requests() {
  const { taskRecords: records, roster, read, check, user, userName } = useDesk();
  // Filter and page live in the address, so Back finds them.
  const [params, setParams] = useSearchParams();
  const filter = requestFilters.find(([value]) => value === params.get("show"))?.[0] ?? "all";
  const after = params.get("after") ?? "";
  const go = (show: RequestFilter, from: string, replace = false) =>
    setParams({ ...(show !== "all" && { show }), ...(from && { after: from }) }, { replace });
  const { rows, previous, next } = requestPage(records, filter, after);
  const names = new Map(roster.map(bot => [bot.id, bot.display_name || bot.id]));
  names.set(user, userName || "You");
  const failed = read.approvals === false;
  const options = requestFilters.map(([value, label]) => ({ value, label, count: value === "all" ? records.length : records.filter(task => taskCategory(task) === value).length }));

  return <PanelPage title="All requests" intro="What is running, what needs you, and what has finished."
    actions={<><Pills label="Show" options={options} value={filter} onChange={show => go(show, "", true)} /><Button onClick={() => { go(filter, "", true); void check(); }}>Refresh</Button></>}
    empty={!records.length && read.approvals === undefined ? "Opening…" : !rows.length && !failed && previous === undefined && emptyTitle(filter)}
    note="Approving lets a job carry on. You’ll see the result when it finishes.">
    {failed && <Notice title="Couldn’t read all requests just now." action={<Button onClick={() => void check()}>Try again</Button>}>
      {records.length ? "What was read before is still shown." : "Nothing could be read."}
    </Notice>}
    {!rows.length && !failed && previous !== undefined && <p>{emptyTitle(filter, true)}</p>}
    <RequestList rows={rows} names={names} previous={previous} next={next} onPage={from => go(filter, from)} />
  </PanelPage>;
}
