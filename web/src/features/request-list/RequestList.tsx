import { TaskDecisionButtons } from "../pending-decisions";
import { useLayoutEffect, useRef } from "react";
import { useLocation } from "react-router-dom";
import type { TaskApproval } from "../../api";
import { HobPortrait } from "../hob-portrait";
import { requestRow } from "../../lib/requestList";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { KeepFocus } from "../../ui/keep-focus";
import { Row, RowList } from "../../ui/row-list";
import "./request-list.css";

// The row last opened from the list, by the list's history entry.
let opened: { entry: string; href: string } | undefined;
// Set by the pager, for the page it leads to.
let turned = false;

/** One page of requests, keeping the reader's place. */
export function RequestList({ rows, names, previous, next, onPage }: {
  rows: TaskApproval[];
  names: ReadonlyMap<string, string>;
  previous?: string;
  next?: string;
  onPage: (after: string) => void;
}) {
  const root = useRef<HTMLDivElement>(null);
  const { key, search } = useLocation();
  const placed = useRef<string>(undefined);
  useLayoutEffect(() => {
    if (!rows.length || placed.current === key) return;
    placed.current = key;
    const links = [...root.current!.querySelectorAll<HTMLElement>(".hb-rows a[href]")];
    if (turned) {
      turned = false;
      root.current!.scrollIntoView({ block: "start" });
      links[0]?.focus({ preventScroll: true });
    } else if (opened?.entry === key) {
      const row = links.find(link => link.getAttribute("href") === opened!.href);
      row?.scrollIntoView({ block: "center" });
      row?.focus({ preventScroll: true });
    }
    opened = undefined;
  }, [key, search, rows.length]);
  const turn = (after: string) => { turned = true; onPage(after); };

  return <div ref={root} className="hb-request-list">
    <KeepFocus>
      {!!rows.length && <RowList>
        {rows.map(task => {
          const row = requestRow(task, names), href = `/approvals/${encodeURIComponent(task.id)}`, verb = row.needs ? "Review" : "Open";
          return <Row key={task.id} lead={row.bot && <HobPortrait bot={row.bot} size={40} />} title={row.title} detail={row.detail}
            end={<><TaskDecisionButtons task={task} /><ButtonLink tone={row.needs ? "primary" : ""} to={href} label={`${verb}: ${row.title}, ${row.detail}`} onClick={() => { opened = { entry: key, href }; }}>{verb}</ButtonLink></>} />;
        })}
      </RowList>}
    </KeepFocus>
    {(previous !== undefined || next !== undefined) && <div className="hb-request-pages">
      {previous !== undefined && <Button onClick={() => turn(previous)}>Previous page</Button>}
      {next !== undefined && <Button onClick={() => turn(next)}>Next page</Button>}
    </div>}
  </div>;
}
