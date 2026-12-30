import { useState } from "react";
import type { Bot, ToolInfo } from "../../api";
import { guideBlocked, toolRows, toolsWith } from "../../lib/hobTools";
import { Button } from "../../ui/button";
import { Card } from "../../ui/card";
import { Toggle } from "../../ui/toggle";
import "./hob-tools.css";

const SHOWN = 6;

/** Each tool a hob may use, on or off. */
export function HobTools({ bot, name, catalogue, error, onRetry, onSave, onRefuse }: {
  bot: Bot; name: string; catalogue?: readonly ToolInfo[]; error?: string; onRetry: () => void;
  onSave: (tools: string[], label: string, on: boolean) => void; onRefuse: (message: string) => void;
}) {
  const [all, setAll] = useState(false);
  const rows = catalogue ? toolRows(bot, catalogue) : [];
  function change(tool: string, label: string, on: boolean) {
    const tools = toolsWith(bot, catalogue!, tool, on);
    if (tools) onSave(tools, label, on);
    else onRefuse(`${name} keeps at least one tool. An empty list would allow every tool.`);
  }
  return <div className="hb-hob-tools">
    <Card title={`What ${name} may do`}>
      {!catalogue ? error ? <><p role="alert">Tools could not be listed. {error}</p><div><Button onClick={onRetry}>Try again</Button></div></> : <p role="status">Listing tools…</p> : <>
        <p>{bot.tools.length ? "Only the tools switched on. Tools added later start off." : "The usual tools. Change one and tools added later start off."}</p>
        <div>
          {(all ? rows : rows.slice(0, SHOWN)).map(row => <Toggle key={row.name} label={row.label} hint={row.hint} checked={row.on}
            onChange={on => change(row.name, row.label, on)} />)}
        </div>
        {guideBlocked(rows, catalogue) && <p role="status">Guides can only be read while Skill view is on.</p>}
        {rows.length > SHOWN && <div><Button expanded={all} onClick={() => setAll(!all)}>{all ? "Show fewer tools" : `Show all ${rows.length} tools`}</Button></div>}
      </>}
    </Card>
  </div>;
}
