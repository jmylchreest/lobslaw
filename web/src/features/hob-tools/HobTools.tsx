import { useState } from "react";
import type { Bot, ToolInfo } from "../../api";
import { hobUses } from "../../lib/hobTools";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Card } from "../../ui/card";
import "./hob-tools.css";

const SHOWN = 10;

/** What a hob may use now, changed only in the editor. */
export function HobTools({ bot, name, catalogue, error, onRetry, change }: {
  /** Set only once both reads are current. */
  bot?: Bot; name: string; catalogue?: readonly ToolInfo[]; error?: string; onRetry: () => void; change?: string;
}) {
  const [all, setAll] = useState(false);
  const uses = !error && bot && catalogue ? hobUses(bot, catalogue) : undefined;
  return <div className="hb-hob-tools">
    <Card title={`What ${name} may do`} icon={change && <ButtonLink to={change} label={`Change what ${name} may do`}>Change</ButtonLink>}>
      {error ? <><p role="alert">Could not read what {name} may do. {error}</p><div><Button onClick={onRetry}>Try again</Button></div></>
        : !uses ? <p role="status">Reading what {name} may do…</p> : <>
          <p>{uses.every ? `Every tool this node has, except GitHub writes, which must be named${bot!.is_coordinator ? "" : ", and tools kept for the lead"}.`
            : uses.tools.length || uses.unlisted.length ? "Only the tools named here." : `${name} may use no tools.`}</p>
          {!!uses.tools.length && <ul>
            {(all ? uses.tools : uses.tools.slice(0, SHOWN)).map(tool => <li key={tool.name}><strong>{tool.label}</strong>{tool.hint && <span>{tool.hint}</span>}</li>)}
          </ul>}
          {uses.tools.length > SHOWN && <div><Button expanded={all} onClick={() => setAll(!all)}>{all ? "Show fewer tools" : `Show all ${uses.tools.length} tools`}</Button></div>}
          {!!uses.unlisted.length && <p>Also named, but not available just now or a learned guide: {uses.unlisted.join(", ")}.</p>}
          {!!uses.unread.length && <p>{uses.unread.join(", ")} can only be read once Skill view is named too.</p>}
          <p className="hb-hob-tools-note">This node’s rules may still ask you first, or refuse.</p>
        </>}
    </Card>
  </div>;
}
