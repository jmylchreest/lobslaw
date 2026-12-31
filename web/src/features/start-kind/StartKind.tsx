import { Link } from "react-router-dom";
import "./start-kind.css";

const KINDS = [
  { kind: "job", label: "A job", to: "/jobs/new" },
  { kind: "watch", label: "Watch for a change", to: "/schedules/monitor" },
] as const;

/** The two ways to start something; the current one isn't a link. */
export function StartKind({ current }: { current: "job" | "watch" }) {
  return <nav className="hb-start-kind" aria-label="What to start">
    {KINDS.map(k => k.kind === current
      ? <span key={k.kind} aria-current="page">{k.label}</span>
      : <Link key={k.kind} to={k.to}>{k.label}</Link>)}
  </nav>;
}
