import { progressAge, type ProgressView } from "./progress";

/** A known percent as a 4px bar; callers render it only when a hob gave one. */
export function ProgressBar({ percent, label }: { percent: number; label: string }) {
  return <span className="hb-progress-bar" role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent}>
    <i style={{ width: `${percent}%` }} />
  </span>;
}

/** A hob's latest step, isolated: the step is the hob's own words, so it stays plain text in its own direction. Name the hob unless the surface around it already does. */
export function ProgressNote({ view, name }: { view: ProgressView; name?: string }) {
  return <span className={`hb-progress-note${view.stale ? " stale" : ""}`}>
    {name && <><strong>{name}</strong> </>}<bdi>{view.step}</bdi> <span className="hb-progress-age">· {progressAge(view)}</span>
  </span>;
}

/** What a piece of work is up to: percent, bar and the hob's step, or the step count when the hob has said nothing. The Team card and the Board share it; name is left out where the card already names the hob. */
export function WorkProgress({ view, name, fallback, label }: { view?: ProgressView; name?: string; fallback: string; label: string }) {
  return <div className="hb-work-progress">
    {view?.percent !== undefined && <ProgressBar percent={view.percent} label={label} />}
    <p className="hb-work-progress-meta">{view ? <ProgressNote view={view} name={name} /> : fallback}</p>
  </div>;
}
