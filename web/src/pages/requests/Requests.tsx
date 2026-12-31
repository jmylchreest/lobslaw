import { useCallback, useEffect, useState } from "react";
import { api, type TaskApproval } from "../../api";
import { useLoad } from "../../components/ui";
import { HobPortrait } from "../../hearth/HobPortrait";
import { emptyTitle, requestRow, requestFilters, taskCategory, type RequestFilter } from "../../lib/requestList";
import { PanelPage } from "../../templates/panel-page";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { KeepFocus } from "../../ui/keep-focus";
import { Notice } from "../../ui/notice";
import { Pills } from "../../ui/pills";
import { Row, RowList } from "../../ui/row-list";

const REFRESH_MS = 5000;

export function Requests() {
  const [after, setAfter] = useState("");
  const [filter, setFilter] = useState<RequestFilter>("all");
  const { data: bots } = useLoad(() => api.listBots());
  const { data, loading, error, reload } = useLoad<{ records?: TaskApproval[]; nextAfterId?: string }>(() => api.taskApprovals(after), [after]);
  useEffect(() => {
    const timer = setInterval(() => void reload(), REFRESH_MS);
    return () => clearInterval(timer);
  }, [reload]);
  const records = data?.records ?? [];
  const visible = records.filter(task => filter === "all" || taskCategory(task) === filter);
  const names = new Map((bots ?? []).map(bot => [bot.id, bot.display_name || bot.id]));
  const refresh = useCallback(() => { setAfter(""); void reload(); }, [reload]);
  const options = requestFilters.map(([value, label]) => ({ value, label, count: value === "all" ? records.length : records.filter(task => taskCategory(task) === value).length }));

  return <PanelPage title="All requests" intro="What is running, what needs you, and what has finished."
    actions={<><Pills label="Show" options={options} value={filter} onChange={setFilter} /><Button onClick={refresh}>Refresh</Button></>}
    empty={loading && !data ? "Opening…" : !error && !!data && !visible.length && emptyTitle(filter, !!(after || data.nextAfterId))}
    note="Approving lets a job carry on. You’ll see the result when it finishes.">
    {error && <Notice title="Couldn’t load requests." action={<Button onClick={() => void reload()}>Try again</Button>}>{error.message}</Notice>}
    <KeepFocus>
      {!error && !!visible.length && <RowList>
        {visible.map(task => {
          const row = requestRow(task, names);
          return <Row key={task.id} lead={row.bot && <HobPortrait bot={row.bot} size={40} />} title={row.title} detail={row.detail}
            end={<ButtonLink tone={row.needs ? "primary" : ""} to={`/approvals/${encodeURIComponent(task.id)}`} label={`${row.needs ? "Review" : "Open"}: ${row.title}, ${row.detail}`}>{row.needs ? "Review" : "Open"}</ButtonLink>} />;
        })}
      </RowList>}
    </KeepFocus>
    {data?.nextAfterId && <Button onClick={() => setAfter(data.nextAfterId!)}>Next page</Button>}
    {data?.nextAfterId && <p>Showing requests from this page.</p>}
  </PanelPage>;
}
