import { Link } from "react-router-dom";
import "./start-kind.css";

const KINDS = [
  { kind: "job", label: "A job", to: "/jobs/new" },
  { kind: "watch", label: "Watch for a change", to: "/schedules/monitor" },
] as const;

/** The two ways to start something. */
export function StartKind({ current, search = "" }: { current: "job" | "watch"; search?: string }) {
  return <nav className="hb-start-kind" aria-label="What to start">
    {KINDS.map(k => <Link key={k.kind} to={k.kind === current ? { search } : k.to} aria-current={k.kind === current ? "page" : undefined}>{k.label}</Link>)}
  </nav>;
}
