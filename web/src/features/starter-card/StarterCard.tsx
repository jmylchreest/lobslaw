import { Link } from "react-router-dom";
import { HobPortrait } from "../hob-portrait";
import { hobStarters } from "../../lib/hobStarters";
import "./starter-card.css";

const TINTS = ["green", "peach", "blue"];

/** A ready-made hob to move in. */
export function StarterCard({ name, description, slot, primary }: { name: string; description: string; slot: number; primary?: boolean }) {
  return <article className="hb-starter-card">
    <div className="hb-starter-band" data-tint={TINTS[slot % TINTS.length]}><HobPortrait bot={name.toLowerCase().replaceAll(" ", "-")} portrait={hobStarters.find(starter => starter.name === name)?.portrait ?? "custom"} size={112} /></div>
    <div className="hb-starter-body">
      <h2>{name}</h2>
      <p>{description}</p>
      <Link className={primary ? "hb-btn primary" : "hb-btn"} to={`/bots/new?${new URLSearchParams({ starter: name })}`} aria-label={`Add this hob: ${name}`}>Add this hob</Link>
    </div>
  </article>;
}
