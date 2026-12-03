import { useEffect, useRef, useState, type ReactNode } from "react";
import { Link } from "react-router-dom";
import type { Bot } from "../api";
import { Icon, type IconName } from "./Icon";
import { loadCatchUp, summarizeCatchUp, type BriefingData, type BriefingItem, type BriefingPrompt, type BriefingSection, type BriefingSource } from "./catchUp";

const sections: { key: BriefingSection; title: string; empty: string; icon: IconName }[] = [
  { key: "needs", title: "Needs you", empty: "Nothing waiting for a decision.", icon: "question" },
  { key: "finished", title: "Finished in the last 24 hours", empty: "No finished work in the last 24 hours.", icon: "check" },
  { key: "underway", title: "Underway", empty: "No work underway.", icon: "working" },
];
const sourceNames: Record<BriefingSource, string> = { workspace: "Workspace jobs and deliveries", approvals: "Task approvals", activity: "Recent agent activity" };

interface Props {
  refresh: number;
  onClose: () => void;
  onRefresh: () => void;
  bots: Bot[];
  team?: string;
  name: string;
  portrait: ReactNode;
  prompts: BriefingPrompt[];
}

export function CatchUpCard({ refresh, onClose, onRefresh, bots, team, name, portrait, prompts }: Props) {
  const [result, setResult] = useState<{ refresh: number; data: BriefingData }>();
  const card = useRef<HTMLElement>(null);
  const loading = result?.refresh !== refresh;
  const data = result?.data;

  useEffect(() => {
    const controller = new AbortController();
    void loadCatchUp(controller.signal).then(data => {
      if (!controller.signal.aborted) setResult({ refresh, data });
    });
    return () => controller.abort();
  }, [refresh]);

  const loaded = !!data;
  useEffect(() => {
    // The first request expands the loading placeholder. Keep the card in
    // view if the opening action still owns focus.
    const panel = card.current?.parentElement;
    if (loaded && panel && panel === document.activeElement) panel.scrollIntoView({ block: "start" });
  }, [loaded]);

  const brief = data && summarizeCatchUp(data, bots, team, prompts);
  const names = new Map(bots.map(bot => [bot.id, bot.display_name || bot.id]));
  const issues = data ? (Object.entries(data.issues) as [BriefingSource, "unavailable" | "partial"][]) : [];
  const partial = (key: BriefingSection) => issues.some(([source]) => source !== "activity" || key !== "needs");

  return <article ref={card} className="hb-catch-up" aria-label="Workshop catch-up">
    <header className="hb-catch-up-head">
      {portrait}
      <div className="grow"><div className="hb-eyebrow">{name} · Workshop brief</div><h2>Workshop catch-up</h2></div>
      <button className="hb-icon-btn" type="button" aria-label="Close catch-up" onClick={onClose}>×</button>
    </header>
    <div className="hb-catch-up-info"><span role="status">{loading || !data ? "Checking the workshop…" : `Checked at ${new Date(data.checkedAt).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })}`}</span>
      <button className="hb-text-btn" type="button" aria-disabled={loading} onClick={() => { if (!loading) onRefresh(); }}>Refresh catch-up</button></div>
    {brief && <div aria-busy={loading}>
      {!!issues.length && <ul className="hb-catch-up-issues" aria-label="Briefing status">
        {issues.map(([source, issue]) => <li key={source}>{sourceNames[source]}: {issue === "partial" ? "only some records loaded." : "unavailable."}</li>)}
      </ul>}
      <div className="hb-catch-up-sections">
        {sections.map(({ key, ...section }) => <CatchUpSection key={key} {...section} items={brief[key]} names={names} partial={partial(key)} />)}
      </div>
    </div>}
  </article>;
}

function CatchUpSection({ title, empty, icon, items, names, partial }: {
  title: string; empty: string; icon: IconName; items: BriefingItem[]; names: Map<string, string>; partial: boolean;
}) {
  const [expanded, setExpanded] = useState(false);
  const extra = items.length - 3;
  return <section className="hb-catch-up-section" aria-label={title}>
    <h3><Icon name={icon} size={16} />{title}</h3>
    {items.length ? <ul>
      {(expanded ? items : items.slice(0, 3)).map(item => <li key={item.id}>
        <div><strong>{item.title}</strong><small>{names.get(item.bot) ?? item.bot} · {item.status}</small></div>
        <Link to={item.to} aria-label={`${item.action}: ${item.title}`}>{item.action} <Icon name="arrow" size={14} /></Link>
      </li>)}
    </ul> : <p>{partial ? "No items in the records that loaded." : empty}</p>}
    {extra > 0 && <button type="button" className="hb-text-btn" aria-expanded={expanded} onClick={() => setExpanded(value => !value)}>
      {expanded ? "Show fewer" : `Show ${extra} more`}
    </button>}
  </section>;
}
