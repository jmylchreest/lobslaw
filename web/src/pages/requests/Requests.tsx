import { PendingDecisions, usePendingDecisions } from "../../features/pending-decisions";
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
  const decisions = usePendingDecisions();
  // Filter and page live in the address, so Back finds them.
  const [params, setParams] = useSearchParams();
  const filter = requestFilters.find(([value]) => value === params.get("show"))?.[0] ?? "all";
  const after = params.get("after") ?? "";
  const go = (show: RequestFilter, from: string, replace = false) =>
    setParams({ ...(show !== "all" && { show }), ...(from && { after: from }) }, { replace });
  const { rows, previous, next } = requestPage(records, filter, after);
  const names = new Map(roster.map(bot => [bot.id, bot.display_name || bot.id]));
  names.set(user, userName || "You");
  const failed = read.approvals === false || decisions.failed;
  const prompts = filter === "all" || filter === "needs" ? decisions.prompts : [];
  const options = requestFilters.map(([value, label]) => ({ value, label, count: (value === "all" ? records.length : records.filter(task => taskCategory(task) === value).length) + (value === "all" || value === "needs" ? decisions.prompts.length : 0) }));

  return <PanelPage title="All requests" intro="What is running, what needs you, and what has finished."
    actions={<><Pills label="Show" options={options} value={filter} onChange={show => go(show, "", true)} /><Button onClick={() => { go(filter, "", true); void check(); void decisions.check(); }}>Refresh</Button></>}
    empty={!decisions.loaded || (!records.length && read.approvals === undefined) ? "Opening…" : !rows.length && !prompts.length && !failed && previous === undefined && emptyTitle(filter)}
    note="Approving lets a job carry on. You’ll see the result when it finishes.">
    {failed && <Notice title="Couldn’t read all requests just now." action={<Button onClick={() => void check()}>Try again</Button>}>
      {records.length ? "What was read before is still shown." : "Nothing could be read."}
    </Notice>}
    {!rows.length && !failed && previous !== undefined && <p>{emptyTitle(filter, true)}</p>}
    {decisions.deliveryFailed && <Notice title="Telegram could not receive a task approval.">Open the Telegram bot and press Start. You can still answer the request here.</Notice>}
    <PendingDecisions prompts={prompts} names={names} />
    <RequestList rows={rows} names={names} previous={previous} next={next} onPage={from => go(filter, from)} />
  </PanelPage>;
}
