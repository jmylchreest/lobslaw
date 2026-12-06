import { Link } from "react-router-dom";
import type { Group } from "../api";
import { Icon } from "./Icon";

const personName = (name: string) => name.replace(/^user:/, "").replace(/^./, c => c.toUpperCase());

export function WorkspaceHeader({ groups, team, user, demo, needsYou, onGroupChange }: {
  groups: Group[]; team?: Group; user: string; demo: boolean; needsYou: number; onGroupChange: (id: string) => void;
}) {
  return <header className="hb-top">
    <Link to="/" aria-label="Hob home"><img width="52" src="/hob/wordmark-hob.webp" alt="Hob" /></Link>
    <div className="hb-workshop">
      {groups.length > 1 ? (
        <select aria-label="Workshop" value={team?.id} onChange={e => onGroupChange(e.target.value)}>
          {groups.map(g => <option key={g.id} value={g.id}>{g.name}</option>)}
        </select>
      ) : team?.name || "Your workshop"}
    </div>
    {user && <span className="hb-header-greet">· {personName(user)}</span>}
    {demo && <span className="hb-demo-label">Sample workshop</span>}
    <div className="hb-summary">
      {needsYou > 0 && <Link to="/inbox?filter=needs" className="attention"><Icon name="question" size={14}/>{needsYou} awaiting you</Link>}
    </div>
    <div className="hb-header-controls">
      <Link to="/settings/delivery" className="hb-icon-btn" aria-label="Sound preferences" title="Sound preferences"><Icon name="sound"/></Link>
      <Link className="hb-user" to="/settings/delivery" aria-label="Account settings" title={demo ? "Account settings · Sample workshop" : "Account settings"}>
        {personName(user).slice(0, 1)}
      </Link>
    </div>
  </header>;
}
